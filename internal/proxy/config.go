package proxy

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

type SpamFilterConfig struct {
	SpamSenders  map[string]struct{}
	SpamKeywords []string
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
	currentList := ""

	for lineNo := 1; scanner.Scan(); lineNo++ {
		line := strings.TrimSpace(stripYAMLComment(scanner.Text()))
		if line == "" {
			continue
		}

		switch {
		case line == "spam_senders:":
			currentList = "spam_senders"
		case line == "spam_keywords:":
			currentList = "spam_keywords"
		case strings.HasSuffix(line, ":"):
			currentList = ""
		case strings.HasPrefix(line, "- "):
			value := strings.TrimSpace(strings.TrimPrefix(line, "- "))
			switch currentList {
			case "spam_senders":
				address := normalizeConfiguredAddress(value)
				if address == "" {
					return SpamFilterConfig{}, fmt.Errorf("line %d: empty spam sender entry", lineNo)
				}
				config.SpamSenders[address] = struct{}{}
			case "spam_keywords":
				keyword := normalizeConfiguredKeyword(value)
				if keyword == "" {
					return SpamFilterConfig{}, fmt.Errorf("line %d: empty spam keyword entry", lineNo)
				}
				config.SpamKeywords = append(config.SpamKeywords, keyword)
			default:
				return SpamFilterConfig{}, fmt.Errorf("line %d: list item outside supported sections", lineNo)
			}
		default:
			return SpamFilterConfig{}, fmt.Errorf("line %d: unsupported yaml syntax %q", lineNo, line)
		}
	}

	if err := scanner.Err(); err != nil {
		return SpamFilterConfig{}, err
	}

	if len(config.SpamSenders) == 0 && len(config.SpamKeywords) == 0 {
		return SpamFilterConfig{}, fmt.Errorf("no spam_senders or spam_keywords configured")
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

func normalizeConfiguredKeyword(value string) string {
	trimmed := strings.TrimSpace(value)
	trimmed = strings.Trim(trimmed, `"'`)
	return strings.ToLower(trimmed)
}
