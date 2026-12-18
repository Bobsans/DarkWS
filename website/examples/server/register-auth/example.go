s := server.New(&server.Options{Authenticate: authenticate})
defer s.Close()
