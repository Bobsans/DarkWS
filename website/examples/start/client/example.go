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

    c, err := client.Dial(ctx, "ws://127.0.0.1:5000/ws", nil)
    if err != nil {
        log.Fatal(err)
    }
    defer c.Close()

    result, err := client.Request[map[string]int](ctx, c, "math:sum", map[string]int{
        "left": 2, "right": 3,
    })
    if err != nil {
        log.Print(err)
        return
    }
    fmt.Println(result["value"])
}
