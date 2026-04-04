package proxy

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestCommandParserParsesFetchAcrossChunks(t *testing.T) {
	parser := &commandParser{}

	commands := parser.Consume([]byte("a uid fet"))
	if len(commands) != 0 {
		t.Fatalf("expected no complete commands, got %d", len(commands))
	}

	commands = parser.Consume([]byte("ch 1 body.peek[header]\r\n"))
	if len(commands) != 1 {
		t.Fatalf("expected one parsed command, got %d", len(commands))
	}

	command := commands[0]
	if command.Tag != "a" {
		t.Fatalf("unexpected tag %q", command.Tag)
	}
	if command.Name != "UID FETCH" {
		t.Fatalf("unexpected command name %q", command.Name)
	}
	if !command.WantsLiteralRewrite {
		t.Fatal("expected FETCH command to request literal rewrite")
	}
}

func TestCommandParserSkipsCommandLiterals(t *testing.T) {
	parser := &commandParser{}
	input := "a append inbox {14}\r\nhello FETCH!\r\nb fetch 1 body[]\r\n"

	commands := parser.Consume([]byte(input))
	if len(commands) != 2 {
		t.Fatalf("expected APPEND and FETCH commands, got %d", len(commands))
	}

	if commands[0].Name != "APPEND" {
		t.Fatalf("unexpected first command %q", commands[0].Name)
	}
	if commands[1].Name != "FETCH" {
		t.Fatalf("unexpected second command %q", commands[1].Name)
	}
	if !commands[1].WantsLiteralRewrite {
		t.Fatal("expected FETCH command after APPEND literal to be detected")
	}
}

func TestRewriteFetchLiteralInjectsSpamFlagAndUpdatesLength(t *testing.T) {
	prefix := "* 1 FETCH (FLAGS (\\Seen) BODY[] {87}\r\n"
	literal := []byte(
		"From: spam@test.com\r\n" +
			"To: test@example.com\r\n" +
			"Subject: Cheap pills\r\n" +
			"\r\n" +
			"Buy cheap pills now!",
	)

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal)

	if !strings.Contains(string(rewrittenLiteral), "X-Spam-Flag: Yes\r\n") {
		t.Fatal("expected X-Spam-Flag header to be injected")
	}

	expectedLength := len(rewrittenLiteral)
	if !strings.Contains(rewrittenPrefix, "{"+strconv.Itoa(expectedLength)+"}\r\n") {
		t.Fatalf("expected rewritten literal length %d in prefix %q", expectedLength, rewrittenPrefix)
	}
}

func TestRewriteFetchLiteralLeavesExistingHeaderUntouched(t *testing.T) {
	prefix := "* 1 FETCH (BODY[] {105}\r\n"
	literal := []byte(
		"From: spam@test.com\r\n" +
			"X-Spam-Flag: Yes\r\n" +
			"Subject: Cheap pills\r\n" +
			"\r\n" +
			"Buy cheap pills now!",
	)

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal)

	if rewrittenPrefix != prefix {
		t.Fatalf("expected prefix to stay unchanged, got %q", rewrittenPrefix)
	}
	if string(rewrittenLiteral) != string(literal) {
		t.Fatal("expected literal to stay unchanged when X-Spam-Flag already exists")
	}
}

func TestFilterRewritesFetchResponse(t *testing.T) {
	serverSide, filterSrc := net.Pipe()
	filterDst, clientSide := net.Pipe()
	commands := make(chan imapCommand, 1)
	commands <- imapCommand{
		Tag:                 "a",
		Name:                "FETCH",
		WantsLiteralRewrite: true,
	}
	close(commands)

	done := make(chan struct{})
	go func() {
		defer close(done)
		filter("test", filterSrc, filterDst, commands)
	}()

	literal := "From: spam@test.com\r\n" +
		"To: test@example.com\r\n" +
		"Subject: Cheap pills\r\n" +
		"\r\n" +
		"Buy cheap pills now!"
	response := "* 1 FETCH (FLAGS (\\Seen) BODY[] {" + strconv.Itoa(len(literal)) + "}\r\n" +
		literal +
		")\r\n" +
		"a OK Fetch completed\r\n"

	readDone := make(chan string, 1)
	go func() {
		data, err := io.ReadAll(clientSide)
		if err != nil {
			t.Errorf("reading filter output failed: %v", err)
			readDone <- ""
			return
		}
		readDone <- string(data)
	}()

	if _, err := io.WriteString(serverSide, response); err != nil {
		t.Fatalf("writing server response failed: %v", err)
	}
	_ = serverSide.Close()

	got := <-readDone
	<-done

	if !strings.Contains(got, "X-Spam-Flag: Yes\r\n") {
		t.Fatalf("expected X-Spam-Flag header in forwarded response, got %q", got)
	}

	expectedLiteralLength := len(strings.Replace(literal, "\r\n\r\n", "\r\nX-Spam-Flag: Yes\r\n\r\n", 1))
	if !strings.Contains(got, "{"+strconv.Itoa(expectedLiteralLength)+"}\r\n") {
		t.Fatalf("expected rewritten literal length %d in response %q", expectedLiteralLength, got)
	}

	if !strings.Contains(got, "a OK Fetch completed\r\n") {
		t.Fatalf("expected tagged completion response, got %q", got)
	}
}

func TestFilterTimingIssueReproducesRace(t *testing.T) {
	serverSide, filterSrc := net.Pipe()
	filterDst, clientSide := net.Pipe()
	commands := make(chan imapCommand, 1)

	done := make(chan struct{})
	go func() {
		defer close(done)
		filter("test-race", filterSrc, filterDst, commands)
	}()

	literal := "From: spam@test.com\r\n" +
		"To: test@example.com\r\n" +
		"Subject: Cheap pills\r\n" +
		"\r\n" +
		"Buy cheap pills now!"
	prefix := "* 1 FETCH (FLAGS (\\Seen) BODY[] {" + strconv.Itoa(len(literal)) + "}\r\n"
	suffix := literal + ")\r\n" + "a OK Fetch completed\r\n"

	readDone := make(chan string, 1)
	go func() {
		data, err := io.ReadAll(clientSide)
		if err != nil {
			t.Errorf("reading filter output failed: %v", err)
			readDone <- ""
			return
		}
		readDone <- string(data)
	}()

	time.Sleep(20 * time.Millisecond)

	commands <- imapCommand{
		Tag:                 "a",
		Name:                "FETCH",
		WantsLiteralRewrite: true,
	}
	close(commands)

	if _, err := io.WriteString(serverSide, prefix+suffix); err != nil {
		t.Fatalf("writing FETCH response failed: %v", err)
	}
	_ = serverSide.Close()

	got := <-readDone
	<-done

	expectedLiteralLength := len(strings.Replace(literal, "\r\n\r\n", "\r\nX-Spam-Flag: Yes\r\n\r\n", 1))
	if !strings.Contains(got, "{"+strconv.Itoa(expectedLiteralLength)+"}\r\n") {
		t.Fatalf("expected rewritten literal length %d in response %q", expectedLiteralLength, got)
	}
	if !strings.Contains(got, "X-Spam-Flag: Yes\r\n") {
		t.Fatalf("expected X-Spam-Flag header in forwarded response, got %q", got)
	}
}
