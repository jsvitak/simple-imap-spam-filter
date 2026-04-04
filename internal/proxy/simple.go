package proxy

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"log"
	"net"
	"net/mail"
	"regexp"
	"runtime"
	"strconv"
	"strings"
)

var (
	literalSuffixPattern = regexp.MustCompile(`(?:~)?\{([0-9]+)\}\r\n$`)
	fullBodyFetchPattern = regexp.MustCompile(`(?i)BODY(?:\.PEEK)?\[\]`)
	headerFetchPattern   = regexp.MustCompile(`(?i)BODY(?:\.PEEK)?\[HEADER[^\]]*\]`)
	rfc822FetchPattern   = regexp.MustCompile(`(?i)(^|[ (])RFC822(?:\.HEADER)?([ )]|$)`)
)

type imapCommand struct {
	Tag                 string
	Name                string
	WantsLiteralRewrite bool
}

type commandParser struct {
	buffer       []byte
	literalBytes int
}

func getGoroutineID() uint64 {
	buf := make([]byte, 64)
	n := runtime.Stack(buf, true)
	var gid uint64
	fmt.Sscanf(string(buf[:n]), "goroutine %d", &gid)
	return gid
}

func HandleConnectionSimple(client net.Conn, serverAddr string) {
	server, err := net.Dial("tcp", serverAddr)
	if err != nil {
		log.Println(err)
		_ = client.Close()
		return
	}

	log.Println("Proxy connection established on " + serverAddr)

	commands := make(chan imapCommand, 32)

	go relayClientToServer("C -> S", client, server, commands)
	go filter("S -> C", server, client, commands)
}

func relayClientToServer(label string, src net.Conn, dst net.Conn, commands chan<- imapCommand) {
	defer close(commands)

	parser := &commandParser{}
	buf := make([]byte, 4096)

	for {
		n, err := src.Read(buf)
		if n > 0 {
			data := buf[:n]
			fmt.Printf("%d %s: %s\n", getGoroutineID(), label, data)

			for _, cmd := range parser.Consume(data) {
				log.Printf("%s queue command tag=%s name=%s rewrite=%t", label, cmd.Tag, cmd.Name, cmd.WantsLiteralRewrite)
				commands <- cmd
			}

			if _, writeErr := dst.Write(data); writeErr != nil {
				log.Println(writeErr)
				closeConnections(src, dst)
				return
			}
		}

		if err != nil {
			if err != io.EOF {
				log.Println(err)
			}
			closeConnections(src, dst)
			return
		}
	}
}

func filter(label string, src net.Conn, dst net.Conn, commands <-chan imapCommand) {
	reader := bufio.NewReader(src)
	pending := make([]imapCommand, 0, 8)

	for {
		pending = drainPendingCommands(commands, pending)
		if len(pending) > 0 {
			log.Printf("%s pending commands: %d, first=%s", label, len(pending), pending[0].Name)
		}

		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			pending = drainPendingCommands(commands, pending)
			if len(pending) > 0 {
				log.Printf("%s pending commands after read: %d, first=%s", label, len(pending), pending[0].Name)
			}

			fmt.Printf("%d %s: %s\n", getGoroutineID(), label, line)

			literalLen, isFetchLiteral := parseFetchLiteralPrefix(line)
			if isFetchLiteral {
				log.Printf("%s server sent FETCH literal prefix bytes=%d active-pending=%t pending=%s", label, literalLen, activeFetchCommand(pending), formatPendingCommands(pending))
			}

			if isFetchLiteral && activeFetchCommand(pending) {
				log.Printf("%s detected FETCH literal prefix with %d bytes", label, literalLen)
				literal := make([]byte, literalLen)
				if _, readErr := io.ReadFull(reader, literal); readErr != nil {
					log.Println(readErr)
					closeConnections(src, dst)
					return
				}

				rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(line, literal)
				if rewrittenPrefix != line || !bytes.Equal(rewrittenLiteral, literal) {
					log.Printf("%s rewrote FETCH literal from %d to %d bytes", label, len(literal), len(rewrittenLiteral))
				} else {
					log.Printf("%s left FETCH literal unchanged", label)
				}

				if _, writeErr := dst.Write([]byte(rewrittenPrefix)); writeErr != nil {
					log.Println(writeErr)
					closeConnections(src, dst)
					return
				}
				if _, writeErr := dst.Write(rewrittenLiteral); writeErr != nil {
					log.Println(writeErr)
					closeConnections(src, dst)
					return
				}
			} else {
				if isFetchLiteral && !activeFetchCommand(pending) {
					log.Printf("%s bypassed FETCH rewrite because no matching pending FETCH command was available", label)
				}

				if tag, ok := parseTaggedResponse(line); ok {
					log.Printf("%s received tagged response for %s", label, tag)
					before := formatPendingCommands(pending)
					pending = removePendingCommand(pending, tag)
					log.Printf("%s pending before remove=%s after=%s", label, before, formatPendingCommands(pending))
				}

				if _, writeErr := dst.Write([]byte(line)); writeErr != nil {
					log.Println(writeErr)
					closeConnections(src, dst)
					return
				}
			}
		}

		if err != nil {
			if err != io.EOF {
				log.Println(err)
			}
			closeConnections(src, dst)
			return
		}
	}
}

func (p *commandParser) Consume(data []byte) []imapCommand {
	p.buffer = append(p.buffer, data...)
	commands := make([]imapCommand, 0, 2)

	for {
		if p.literalBytes > 0 {
			if len(p.buffer) < p.literalBytes {
				p.literalBytes -= len(p.buffer)
				p.buffer = p.buffer[:0]
				return commands
			}

			p.buffer = p.buffer[p.literalBytes:]
			p.literalBytes = 0
			continue
		}

		lineEnd := bytes.Index(p.buffer, []byte("\r\n"))
		if lineEnd < 0 {
			return commands
		}

		line := string(p.buffer[:lineEnd+2])
		p.buffer = p.buffer[lineEnd+2:]

		if cmd, literalBytes, ok := parseCommandLine(line); ok {
			commands = append(commands, cmd)
			p.literalBytes = literalBytes
		}
	}
}

func parseCommandLine(line string) (imapCommand, int, bool) {
	trimmed := strings.TrimSuffix(line, "\r\n")
	fields := strings.Fields(trimmed)
	if len(fields) < 2 {
		return imapCommand{}, parseLineLiteralLength(line), false
	}

	tag := fields[0]
	index := 1
	isUID := strings.EqualFold(fields[index], "UID")
	if isUID {
		index++
		if len(fields) <= index {
			return imapCommand{Tag: tag, Name: "UID"}, parseLineLiteralLength(line), true
		}
	}

	name := strings.ToUpper(fields[index])
	args := ""
	if len(fields) > index+1 {
		args = strings.Join(fields[index+1:], " ")
	}

	commandName := name
	if isUID {
		commandName = "UID " + name
	}

	log.Println("Found command " + commandName + " with args " + args)

	return imapCommand{
		Tag:                 tag,
		Name:                commandName,
		WantsLiteralRewrite: name == "FETCH" && wantsFetchLiteralRewrite(args),
	}, parseLineLiteralLength(line), true
}

func wantsFetchLiteralRewrite(raw string) bool {
	upper := strings.ToUpper(raw)
	return fullBodyFetchPattern.MatchString(upper) ||
		headerFetchPattern.MatchString(upper) ||
		rfc822FetchPattern.MatchString(upper)
}

func parseLineLiteralLength(line string) int {
	matches := literalSuffixPattern.FindStringSubmatch(line)
	if matches == nil {
		return 0
	}

	length, err := strconv.Atoi(matches[1])
	if err != nil {
		return 0
	}
	return length
}

func drainPendingCommands(commands <-chan imapCommand, pending []imapCommand) []imapCommand {
	for {
		select {
		case cmd, ok := <-commands:
			if !ok {
				return pending
			}
			log.Printf("S -> C drain command tag=%s name=%s rewrite=%t", cmd.Tag, cmd.Name, cmd.WantsLiteralRewrite)
			pending = append(pending, cmd)
			log.Printf("S -> C pending after drain=%s", formatPendingCommands(pending))
		default:
			return pending
		}
	}
}

func activeFetchCommand(pending []imapCommand) bool {
	return len(pending) > 0 && pending[0].WantsLiteralRewrite
}

func parseFetchLiteralPrefix(line string) (int, bool) {
	upper := strings.ToUpper(line)
	if !strings.HasPrefix(line, "* ") || !strings.Contains(upper, " FETCH ") {
		return 0, false
	}

	if !wantsFetchLiteralRewrite(upper) {
		return 0, false
	}

	length := parseLineLiteralLength(line)
	return length, length > 0
}

func parseTaggedResponse(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	fields := strings.Fields(trimmed)
	if len(fields) < 2 {
		return "", false
	}

	tag := fields[0]
	if tag == "*" || tag == "+" {
		return "", false
	}
	return tag, true
}

func removePendingCommand(pending []imapCommand, tag string) []imapCommand {
	for i, cmd := range pending {
		if cmd.Tag == tag {
			return append(pending[:i], pending[i+1:]...)
		}
	}
	return pending
}

func rewriteFetchLiteral(prefix string, literal []byte) (string, []byte) {
	rewrittenLiteral, changed := injectSpamFlag(literal)
	if !changed {
		return prefix, literal
	}

	return replaceLiteralLength(prefix, len(rewrittenLiteral)), rewrittenLiteral
}

func injectSpamFlag(message []byte) ([]byte, bool) {
	insertAt, newline, ok := findHeaderInsertPoint(message)
	if !ok {
		return message, false
	}

	from, hasSpamFlag := inspectHeaders(message[:insertAt], newline)
	if hasSpamFlag || !isSpamSender(from) {
		return message, false
	}

	injection := []byte("X-Spam-Flag: Yes" + newline)
	rewritten := make([]byte, 0, len(message)+len(injection))
	rewritten = append(rewritten, message[:insertAt]...)
	rewritten = append(rewritten, injection...)
	rewritten = append(rewritten, message[insertAt:]...)
	return rewritten, true
}

func findHeaderInsertPoint(message []byte) (int, string, bool) {
	if index := bytes.Index(message, []byte("\r\n\r\n")); index >= 0 {
		return index + 2, "\r\n", true
	}
	if index := bytes.Index(message, []byte("\n\n")); index >= 0 {
		return index + 1, "\n", true
	}
	return 0, "", false
}

func inspectHeaders(headerBytes []byte, newline string) (from string, hasSpamFlag bool) {
	lines := bytes.Split(headerBytes, []byte(newline))
	currentName := ""
	currentValue := strings.Builder{}

	finalize := func() {
		if currentName == "" {
			return
		}

		switch {
		case strings.EqualFold(currentName, "From"):
			from = currentValue.String()
		case strings.EqualFold(currentName, "X-Spam-Flag"):
			hasSpamFlag = true
		}
	}

	for _, line := range lines {
		if len(line) == 0 {
			continue
		}

		if line[0] == ' ' || line[0] == '\t' {
			if currentName != "" {
				currentValue.WriteByte(' ')
				currentValue.WriteString(strings.TrimSpace(string(line)))
			}
			continue
		}

		finalize()

		parts := bytes.SplitN(line, []byte(":"), 2)
		if len(parts) != 2 {
			currentName = ""
			currentValue.Reset()
			continue
		}

		currentName = string(parts[0])
		currentValue.Reset()
		currentValue.WriteString(strings.TrimSpace(string(parts[1])))
	}

	finalize()
	return from, hasSpamFlag
}

func isSpamSender(raw string) bool {
	if raw == "" {
		return false
	}

	if addresses, err := mail.ParseAddressList(raw); err == nil {
		for _, address := range addresses {
			if strings.EqualFold(address.Address, "spam@test.com") {
				return true
			}
		}
	}

	trimmed := strings.TrimSpace(raw)
	trimmed = strings.Trim(trimmed, "<>")
	return strings.EqualFold(trimmed, "spam@test.com")
}

func replaceLiteralLength(prefix string, literalLength int) string {
	matches := literalSuffixPattern.FindStringSubmatchIndex(prefix)
	if matches == nil {
		return prefix
	}

	start := matches[2]
	end := matches[3]
	return prefix[:start] + strconv.Itoa(literalLength) + prefix[end:]
}

func closeConnections(connections ...net.Conn) {
	for _, conn := range connections {
		if conn != nil {
			_ = conn.Close()
		}
	}
}

func formatPendingCommands(pending []imapCommand) string {
	if len(pending) == 0 {
		return "<empty>"
	}

	parts := make([]string, 0, len(pending))
	for _, cmd := range pending {
		parts = append(parts, fmt.Sprintf("%s:%s:rewrite=%t", cmd.Tag, cmd.Name, cmd.WantsLiteralRewrite))
	}
	return strings.Join(parts, ", ")
}
