const item = await client.request<Item>("item:read", { id: 42 }, {
  signal: AbortSignal.timeout(5000), requireData: true,
});
