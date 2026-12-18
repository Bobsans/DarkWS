package main

import (
    "context"
    "crypto/rand"
    "log"
    "net/http"
    "strings"
    "sync"
    "time"
    "unicode/utf16"

    "github.com/Bobsans/DarkWS/go/v5/server"
)

func nickname(ctx context.Context, r *http.Request, token string) (*server.Session, error) {
    if strings.TrimSpace(token) == "" || len(utf16.Encode([]rune(token))) > 32 {
        return nil, nil
    }
    return &server.Session{ID: rand.Text(), Groups: []string{"chat"}, Value: token}, nil
}
