const client = new DarkWs({
  host: "example.com", path: "/ws", secure: true,
  requestTimeout: 30000,
  authenticationToken: () => tokenStore.current(),
});
await client.connectAsync();
