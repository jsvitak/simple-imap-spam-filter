package proxy

import (
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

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
		filter("test", filterSrc, filterDst, commands, testSpamFilterConfig())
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
		filter("test-race", filterSrc, filterDst, commands, testSpamFilterConfig())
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
