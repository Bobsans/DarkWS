const off = client.onActionAsync<Item>("item:changed", async (item, signal) => {
  await updateView(item, signal);
});
