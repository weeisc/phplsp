package main

import (
	"flag"
	"fmt"
	"log"
	"os"

	"github.com/weeisc/phplsp/internal/server"
)

func main() {
	showVersion := flag.Bool("version", false, "print server version and exit")
	_ = flag.Bool("stdio", true, "communicate over stdio (default)")
	flag.Parse()

	if *showVersion {
		fmt.Printf("%s %s\n", server.ServerName, server.ServerVersion)
		return
	}

	// Never write logs to stdout; stdout carries the LSP JSON-RPC stream.
	logger := log.New(os.Stderr, "[phplsp] ", log.LstdFlags|log.Lmsgprefix)
	srv, err := server.New(os.Stdin, os.Stdout, logger)
	if err != nil {
		logger.Fatalf("failed to start server: %v", err)
	}
	os.Exit(srv.Run())
}
