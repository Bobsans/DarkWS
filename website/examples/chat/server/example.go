func main() {
    s := server.New(&server.Options{Authenticate: nickname})
    defer s.Close()
    registerChat(s, &History{})
    mux := http.NewServeMux()
    mux.Handle("/ws", s)
    mux.Handle("/", http.FileServer(http.Dir("wwwroot")))
    app := &http.Server{
        Addr: "127.0.0.1:5000", Handler: mux,
        ReadHeaderTimeout: 5 * time.Second,
    }
    log.Print(app.ListenAndServe())
}
