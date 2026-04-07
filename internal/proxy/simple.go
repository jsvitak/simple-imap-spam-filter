package proxy

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"runtime"
)

type UpstreamConfig struct {
	Address       string
	UseTLS        bool
	TLSSkipVerify bool
	TLSServerName string
}

func getGoroutineID() uint64 {
	buf := make([]byte, 64)
	n := runtime.Stack(buf, true)
	var gid uint64
	fmt.Sscanf(string(buf[:n]), "goroutine %d", &gid)
	return gid
}

func HandleConnectionSimple(client net.Conn, upstream UpstreamConfig, config SpamFilterConfig) {
	server, err := dialUpstream(upstream)
	if err != nil {
		log.Println(err)
		_ = client.Close()
		return
	}

	log.Printf("Proxy connection established on %s (tls=%t)", upstream.Address, upstream.UseTLS)

	commands := make(chan imapCommand, 32)

	go relayClientToServer("C -> S", client, server, commands)
	go filter("S -> C", server, client, commands, config)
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

func dialUpstream(upstream UpstreamConfig) (net.Conn, error) {
	if !upstream.UseTLS {
		return net.Dial("tcp", upstream.Address)
	}

	tlsConfig := &tls.Config{
		InsecureSkipVerify: upstream.TLSSkipVerify,
	}
	if upstream.TLSServerName != "" {
		tlsConfig.ServerName = upstream.TLSServerName
	}

	return tls.Dial("tcp", upstream.Address, tlsConfig)
}

func filter(label string, src net.Conn, dst net.Conn, commands <-chan imapCommand, config SpamFilterConfig) {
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

				rewrittenPrefix, rewrittenLiteral := rewriteFetchLiteral(line, literal, config)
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

func closeConnections(connections ...net.Conn) {
	for _, conn := range connections {
		if conn != nil {
			_ = conn.Close()
		}
	}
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
