package main

import (
	"flag"
	"log"
	"net"
	"simple-imap-spam-filter/internal/proxy"
	"strconv"
)

const (
	defaultListenHost = ""
	defaultListenPort = 1143
	defaultServerHost = "localhost"
	defaultServerPort = 31143
	defaultConfigPath = "config.yaml"
)

func main() {
	log.SetFlags(log.LstdFlags | log.Lmicroseconds)

	listenHost := flag.String("server", defaultListenHost, "Hostname or IP address where the proxy listens")
	listenPort := flag.Int("port", defaultListenPort, "Port where the proxy listens")
	proxyHost := flag.String("proxy-host", defaultServerHost, "Hostname of the upstream IMAP server")
	proxyPort := flag.Int("proxy-port", defaultServerPort, "Port of the upstream IMAP server")
	configPath := flag.String("config", defaultConfigPath, "Path to YAML config file with spam sender addresses")
	flag.Parse()

	listenAddr := net.JoinHostPort(*listenHost, strconv.Itoa(*listenPort))
	serverAddr := net.JoinHostPort(*proxyHost, strconv.Itoa(*proxyPort))

	config, err := proxy.LoadSpamFilterConfig(*configPath)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Loaded %d spam sender addresses from %s", len(config.SpamSenders), *configPath)

	listener, err := net.Listen("tcp", listenAddr)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("Proxy listening on %s and forwarding to %s", listenAddr, serverAddr)
	for {
		clientConn, err := listener.Accept()
		if err != nil {
			continue
		}
		go proxy.HandleConnectionSimple(clientConn, serverAddr, config)
	}

}
