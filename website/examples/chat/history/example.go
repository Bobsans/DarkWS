type ChatMessage struct {
    Author string    `json:"author"`
    Text   string    `json:"text"`
    SentAt time.Time `json:"sentAt"`
}

type History struct {
    mu       sync.Mutex
    messages []ChatMessage
}

func (h *History) add(m ChatMessage) {
    h.mu.Lock()
    defer h.mu.Unlock()
    h.messages = append(h.messages, m)
    if len(h.messages) > 50 {
        h.messages = h.messages[1:]
    }
}

func (h *History) latest() []ChatMessage {
    h.mu.Lock()
    defer h.mu.Unlock()
    return append([]ChatMessage{}, h.messages...)
}
