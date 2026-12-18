client.onAction<{ value: number }>("math:summed", result => {
  console.log("Someone computed", result.value);
});
