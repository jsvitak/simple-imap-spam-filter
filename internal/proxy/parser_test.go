package proxy

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func testSpamFilterConfig() SpamFilterConfig {
	return SpamFilterConfig{
		SpamSenders: map[string]struct{}{
			"spam@test.com":  {},
			"scam@test.com":  {},
			"phish@test.com": {},
		},
		SpamKeywords: []string{"cheap pills", "lottery"},
	}
}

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

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal, testSpamFilterConfig())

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

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal, testSpamFilterConfig())

	if rewrittenPrefix != prefix {
		t.Fatalf("expected prefix to stay unchanged, got %q", rewrittenPrefix)
	}
	if string(rewrittenLiteral) != string(literal) {
		t.Fatal("expected literal to stay unchanged when X-Spam-Flag already exists")
	}
}

func TestRewriteFetchLiteralInjectsSpamFlagForKeyword(t *testing.T) {
	prefix := "* 1 FETCH (BODY[] {102}\r\n"
	literal := []byte(
		"From: normal@test.com\r\n" +
			"To: test@example.com\r\n" +
			"Subject: Weekend plans\r\n" +
			"\r\n" +
			"Get your cheap pills today.",
	)

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal, testSpamFilterConfig())

	if !strings.Contains(string(rewrittenLiteral), "X-Spam-Flag: Yes\r\n") {
		t.Fatal("expected X-Spam-Flag header to be injected for spam keyword")
	}
	if !strings.Contains(rewrittenPrefix, "{"+strconv.Itoa(len(rewrittenLiteral))+"}\r\n") {
		t.Fatalf("expected rewritten literal length %d in prefix %q", len(rewrittenLiteral), rewrittenPrefix)
	}
}

func TestRewriteFetchLiteralLeavesNonSpamMessageUntouched(t *testing.T) {
	prefix := "* 1 FETCH (BODY[] {92}\r\n"
	literal := []byte(
		"From: normal@test.com\r\n" +
			"To: test@example.com\r\n" +
			"Subject: Meeting notes\r\n" +
			"\r\n" +
			"Please review the minutes.",
	)

	rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(prefix, literal, testSpamFilterConfig())

	if rewrittenPrefix != prefix {
		t.Fatalf("expected prefix to stay unchanged, got %q", rewrittenPrefix)
	}
	if string(rewrittenLiteral) != string(literal) {
		t.Fatal("expected non-spam literal to stay unchanged")
	}
}

func TestLoadSpamFilterConfig(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")
	content := "spam_senders:\n  - spam@test.com\n  - \"Scam@Test.com\"\n  - '<phish@test.com>'\nspam_keywords:\n  - \"Cheap Pills\"\n  - lottery\n"

	if err := os.WriteFile(configPath, []byte(content), 0o600); err != nil {
		t.Fatalf("writing config failed: %v", err)
	}

	config, err := LoadSpamFilterConfig(configPath)
	if err != nil {
		t.Fatalf("loading config failed: %v", err)
	}

	for _, address := range []string{"spam@test.com", "scam@test.com", "phish@test.com"} {
		if _, ok := config.SpamSenders[address]; !ok {
			t.Fatalf("expected normalized address %q in config", address)
		}
	}
	for _, keyword := range []string{"cheap pills", "lottery"} {
		found := false
		for _, configured := range config.SpamKeywords {
			if configured == keyword {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("expected normalized keyword %q in config", keyword)
		}
	}
}

func TestLoadSpamFilterConfigRejectsMissingRules(t *testing.T) {
	tempDir := t.TempDir()
	configPath := filepath.Join(tempDir, "config.yaml")

	if err := os.WriteFile(configPath, []byte("spam_senders:\nspam_keywords:\n"), 0o600); err != nil {
		t.Fatalf("writing config failed: %v", err)
	}

	if _, err := LoadSpamFilterConfig(configPath); err == nil {
		t.Fatal("expected config load to fail without spam senders or keywords")
	}
}
