import DarkWs from "darkws";

const client = new DarkWs({ secure: true, host: "example.com", path: "/ws" });
await client.connectAsync();
