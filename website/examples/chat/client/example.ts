import DarkWs from "darkws";

type ChatMessage = { author: string; text: string; sentAt: string };

const name = prompt("Your nickname")?.trim() || "guest";
const list = document.querySelector("#messages")!;
const form = document.querySelector<HTMLFormElement>("#send")!;
const input = form.querySelector("input")!;

const chat = new DarkWs({
  secure: location.protocol === "https:",
  path: "/ws",
  authenticationToken: () => name,
});

function line(text: string) {
  const item = document.createElement("li");
  item.textContent = text;
  list.append(item);
}

chat.onAction<ChatMessage>("chat:message", m => line(`${m.author}: ${m.text}`));
chat.onAction<{ name: string }>("chat:joined", p => line(`${p.name} joined`));
chat.onAction<{ name: string }>("chat:left", p => line(`${p.name} left`));

// "open" fires after authentication, on the first connection and after every reconnect.
chat.on("open", async event => {
  if (!chat.isCurrentSocket(event)) return;
  const history = await chat.request<ChatMessage[]>("chat:history");
  list.replaceChildren();
  history.forEach(m => line(`${m.author}: ${m.text}`));
});

chat.on("sessionRestoreFailed", () => {
  chat.close();
  alert("This nickname was rejected.");
});

form.addEventListener("submit", async event => {
  event.preventDefault();
  await chat.request("chat:send", { text: input.value });
  input.value = "";
});

chat.connect();
