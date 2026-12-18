s := server.New(nil)
defer s.Close()
registerMessages(s)
mux.Handle("/ws", s)
