s := server.New(&server.Options{
    AllowedOrigins: []string{"https://app.example.com"},
})
defer s.Close()
