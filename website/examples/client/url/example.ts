new DarkWs({ secure: true, path: "/ws", query: () => ({ token: ticket() }) });
