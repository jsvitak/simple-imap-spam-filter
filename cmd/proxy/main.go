package main

import (
	"log"
	"net"
	"simple-imap-spam-filter/internal/proxy"
)

const (
	listenAddr = ":1143"
	serverAddr = "localhost:31143"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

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
		go proxy.HandleConnectionSimple(clientConn, serverAddr)
	}

}
