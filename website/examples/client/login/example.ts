await client.authenticate(token); // sends auth:<token>, waits for auth:success
await client.request("message:send", { text: "Hello" });
await client.logout();            // sends logout, waits for logout:success
