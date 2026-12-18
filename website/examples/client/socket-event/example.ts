client.on("close", event => {
  if (!client.isCurrentSocket(event)) return;
  showOffline(event.code);
});
