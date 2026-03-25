package proxy

import (
	"fmt"
	"log"
	"net"
	"regexp"
	"runtime"
)

type ImapState int

const (
	NoState ImapState = iota
	Fetch
)

func getGoroutineID() uint64 {
	buf := make([]byte, 64) // buffer to hold stack trace
	n := runtime.Stack(buf, true)
	var gid uint64
	// Extract the goroutine ID from the stack trace
	fmt.Sscanf(string(buf[:n]), "goroutine %d", &gid)
	return gid
}

func HandleConnectionSimple(client net.Conn, serverAddr string) {
	server, err := net.Dial("tcp", serverAddr)
	if err != nil {
		log.Println(err)
		client.Close()
		return
	}
	log.Println("Proxy connection established on " + serverAddr)
	go pass("C -> S", client, server)
	go filter("S -> C", server, client)

}

func pass(label string, src net.Conn, dst net.Conn) {
	buf := make([]byte, 4096)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			data := buf[:n]
			fmt.Printf("%d %s: %s\n", getGoroutineID(), label, data)
			dst.Write(data)
		}
		if err != nil {
			fmt.Println(err)
			src.Close()
			dst.Close()
			return
		}
	}
}

func filter(label string, src net.Conn, dst net.Conn) {
	// read the whole message first
	buf := make([]byte, 4096)
	msg := ""
	//content := ""
	//var contentLen = 0
	for {
		n, err := src.Read(buf)
		if n > 0 {
			data := buf[:n]
			fmt.Printf("%d %s: %s\n", getGoroutineID(), label, data)
			msg += string(data)
			//dst.Write(data)
		}
		if err != nil {
			fmt.Println(err)
			src.Close()
			dst.Close()
			return
		}
		if n == 0 {
			break
		}
	}

	state := NoState

	if state == NoState {
		fetchPattern := `^\* [A-Z0-9]{1,10} FETCH .{0,100}\[\].{0,100} \{([0-9]+)\}`
		re := regexp.MustCompile(fetchPattern)
		matches := re.FindStringSubmatch(msg)
		if matches != nil {
			//contentLen, _ := strconv.Atoi(matches[1])
			state = Fetch
		}
	}

	if state == NoState {
		dst.Write([]byte(msg))
		dst.Close()
	}

	if state == Fetch {
		/*
			fetchOkPattern := `([A-Z0-9]{1,10}) OK[A-Z0-9 ]{0,73}\r\n$`
			re := regexp.MustCompile(fetchOkPattern)
			matches := re.FindStringSubmatch(msg)
		*/

		fromPattern := `^From: (.+)\r\n`
		re := regexp.MustCompile(fromPattern)
		matches := re.FindStringSubmatch(msg)
		if matches != nil {
			if matches[1] == "spam@test.com" {
				msg += "\r\n" + "X-Spam-Flag: Yes"
				dst.Write([]byte(msg))
			}
		}
		return
	}

}
