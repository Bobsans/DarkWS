s := server.New(&server.Options{
    MaxConcurrentBroadcastSends:        16,
    MaxMessageSizeBytes:                256 * 1024,
    MaxConcurrentRequestsPerConnection: 8,
    AllowedOrigins:                     []string{"https://app.example.com"},
})
defer s.Close()
