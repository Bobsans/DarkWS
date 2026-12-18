package main

import (
    "context"
    "fmt"
    "log"
    "time"

    "github.com/Bobsans/DarkWS/go/v5/client"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer cancel()
    c, err := client.Dial(ctx, "ws://127.0.0.1:5000/ws", &client.Options{
        Token: func(context.Context) (string, error) { return "Alice", nil },
    })
    if err != nil {
        log.Print(err)
        return
    }
    defer c.Close()
    events, err := c.Subscribe("chat:message")
    if err != nil {
        log.Print(err)
        return
    }
    defer events.Close()
    history, err := c.Call(ctx, "chat:history")
    if err != nil {
        log.Print(err)
        return
    }
    fmt.Println(string(history))
    if _, err := c.Call(ctx, "chat:send", map[string]string{"text": "Hello"}); err != nil {
        log.Print(err)
        return
    }
    select {
    case message, ok := <-events.C:
        if ok {
            fmt.Println(string(message))
        } else {
            log.Print(events.Err())
        }
    case <-ctx.Done():
        log.Print(ctx.Err())
    }
}
