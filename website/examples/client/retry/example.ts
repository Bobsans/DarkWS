const controller = new AbortController();
const item = await client.request<Item>("item:read", { id: 42 }, {
  signal: controller.signal, requireData: true,
  timeout: 5000, retry: { connectionClosed: 1, timeout: 1, jitter: 250 },
});
