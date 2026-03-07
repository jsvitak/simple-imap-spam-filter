package main

import (
	"fmt"
	"log"
	"net"
)

const (
	listenAddr = ":143"
	serverAddr = "localhost:1143"
)

func main() {
	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatal(err)
	}
	log.Println("Proxy listening on " + listenAddr)
	for {
		clientConn, err := listener.Accept()
		if err != nil {
			continue
		}
		go handleConnection(clientConn)
	}

}

func handleConnection(client net.Conn) {
	server, err := net.Dial("tcp", serverAddr)
	if err != nil {
		log.Println(err)
		client.Close()
		return
	}
	log.Println("Proxy connection established on " + serverAddr)
	go pipe("C -> S", client, server)
	go pipe("S -> C", server, client)

}

func pipe(label string, src net.Conn, dst net.Conn) {
	buf := make([]byte, 4096)
	for {
		n, err := src.Read(buf)
		if n > 0 {
			data := buf[:n]
			fmt.Printf("%s: %s\n", label, data)
			dst.Write(data)
		}
		if err != nil {
			src.Close()
			dst.Close()
			return
		}
	}
}

/*
reader := bufio.NewReader(conn)

line, err := reader.ReadString('\n')
if err != nil {
log.Fatal(err)
}
*/
