const client = new DarkWs({ secure: true, path: "/ws", reconnect: false });
await client.connectAsync();
