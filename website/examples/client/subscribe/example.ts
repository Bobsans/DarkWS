const off = client.onAction<Message>("message:created", message => append(message));
// Later, to unsubscribe:
off(); // idempotent
