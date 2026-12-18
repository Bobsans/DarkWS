// Command interop serves the test contract until its parent closes stdin.
package main

import (
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/interop"
)

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		log.Fatal(err)
	}
	s := interop.New()
	defer s.Close()
	mux := http.NewServeMux()
	mux.Handle("/ws", s)
	httpServer := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Fatal(err)
		}
	}()
	fmt.Printf("ws://%s/ws\n", listener.Addr())
	_, _ = io.Copy(io.Discard, os.Stdin)
	httpServer.Close()
}
