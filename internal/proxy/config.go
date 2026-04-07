package proxy

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type SpamFilterConfig struct {
	SpamSenders map[string]struct{}
}

func LoadSpamFilterConfig(path string) (SpamFilterConfig, error) {
	file, err := os.Open(path)
	if err != nil {
		return SpamFilterConfig{}, err
	}
	defer file.Close()

	config := SpamFilterConfig{
		SpamSenders: make(map[string]struct{}),
	}

	scanner := bufio.NewScanner(file)
	inSpamSenders := false

	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(stripYAMLComment(scanner.Text()))
		if line == "" {
			continue
		}

		switch {
		case line == "spam_senders:":
			inSpamSenders = true
		case strings.HasSuffix(line, ":"):
			inSpamSenders = false
		case strings.HasPrefix(line, "- "):
			if !inSpamSenders {
				return SpamFilterConfig{}, fmt.Errorf("line %d: list item outside spam_senders", lineNo)
			}

			address := normalizeConfiguredAddress(strings.TrimSpace(strings.TrimPrefix(line, "- ")))
			if address == "" {
				return SpamFilterConfig{}, fmt.Errorf("line %d: empty spam sender entry", lineNo)
			}
			config.SpamSenders[address] = struct{}{}
		default:
			return SpamFilterConfig{}, fmt.Errorf("line %d: unsupported yaml syntax %q", lineNo, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return SpamFilterConfig{}, err
	}

	if len(config.SpamSenders) == 0 {
		return SpamFilterConfig{}, fmt.Errorf("no spam_senders configured")
	}

	return config, nil
}

func stripYAMLComment(line string) string {
	if idx := strings.Index(line, "#"); idx >= 0 {
		return line[:idx]
	}
	return line
}

func normalizeConfiguredAddress(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.Trim(trimmed, `"'`)
	trimmed = strings.Trim(trimmed, "<>")
	return strings.ToLower(trimmed)
}
