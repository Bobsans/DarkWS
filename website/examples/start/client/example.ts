import DarkWs from "darkws";

const client = new DarkWs({
  host: "127.0.0.1:5000",
  secure: false,
  path: "/ws",
}).connect();

const result = await client.request<{ value: number }>("math:sum", { left: 2, right: 3 });
console.log(result.value); // 5
client.close();
