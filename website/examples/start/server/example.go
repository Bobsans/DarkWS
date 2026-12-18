package main

import (
    "context"
    "log"
    "net/http"
    "time"

    "github.com/Bobsans/DarkWS/go/v5/server"
)

type Sum struct {
    Left  int `json:"left"`
    Right int `json:"right"`
}

func main() {
    s := server.New(&server.Options{
        AllowedOrigins: []string{"http://127.0.0.1:5173"},
    })
    defer s.Close()

    server.Handle(s, "math:sum", func(ctx context.Context, input Sum) (map[string]int, error) {
        return map[string]int{"value": input.Left + input.Right}, nil
    }, server.AllowAnonymous)

    mux := http.NewServeMux()
    mux.Handle("/ws", s)
    app := &http.Server{
        Addr: "127.0.0.1:5000", Handler: mux,
        ReadHeaderTimeout: 5 * time.Second,
    }
    log.Print(app.ListenAndServe())
}
