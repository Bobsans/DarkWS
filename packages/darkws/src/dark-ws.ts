export type DarkWsState = "disconnected" | "connecting" | "connected" | "reconnecting" | "closed";

export interface DarkWsStats {
  state: DarkWsState;
  pendingRequests: number;
  subscriptions: number;
  connectionAttempts: number;
  connections: number;
  reconnections: number;
  requests: number;
  requestErrors: number;
  retries: number;
  responseTimeouts: number;
  notifications: number;
  subscriptionOverflows: number;
  backgroundErrors: number;
  droppedErrors: number;
}

export interface DarkWsEvents {
  stateChanged: [DarkWsState, DarkWsState];
  open: [Event];
  /** Automatic authentication failed. The socket closes unless anonymous fallback is enabled. */
  sessionRestoreFailed: [Error, Event];
  close: [CloseEvent];
  error: [Event];
  message: [unknown, MessageEvent];
  send: [unknown];
  clientError: [Error];
}

export interface DarkWsOptions {
  /** Receives only event names and diagnostic categories, never wire data. */
  logger?: (event: string, fields: Readonly<Record<string, string>>) => void;
  disableHeartbeat?: boolean;
  host?: string;
  path: string;
  query?: Record<string, string> | (() => Record<string, string>);
  secure: boolean;
  canConnect?: () => boolean;
  beforeConnect?: () => Promise<unknown>;
  authenticationToken?: () => string | null | undefined | Promise<string | null | undefined>;
  /** Stop if the configured provider fails or has no token. Defaults to true with a provider. */
  requireAuthentication?: boolean;
  /** Reject malformed frames and stop reconnecting until an explicit connect(). Default true. */
  strictProtocol?: boolean;
  /** Only a text pong satisfies an outstanding heartbeat. Default true. */
  requirePong?: boolean;
  /** UTF-8 bytes per incoming text message. Default 1 MiB. Zero disables the limit. */
  maxMessageSizeBytes?: number;
  /** Waiting broadcasts per async subscription, excluding the callback in progress. Default 256. */
  notificationQueueCapacity?: number;
  /** Convert application data without changing protocol identifiers or control messages. */
  encodeData?: (data: unknown) => unknown;
  decodeData?: (data: unknown) => unknown;
  requestTimeout?: number;
  /** Wait for previous browser writes to drain before sending. Default 30000 ms. Zero disables it. */
  sendTimeout?: number;
  /** Maximum wait for the browser close event in closeAsync. Default 5000 ms. */
  closeTimeout?: number;
  /** Maximum pending request/authenticate/logout calls, including waits and retries. Default 256; positive safe integer. */
  maxPendingRequests?: number;
  /** Default options per action; explicit request options override them field by field. Not used by authenticate/logout. */
  requestOptions?: (action: string) => DarkWsRequestOptions | undefined;
  /** Reply timeout for authentication and logout, including session restore. Default 30000 ms; 0 disables it. */
  controlTimeout?: number;
  reconnect?: boolean;
  /** Initial reconnect delay before jitter and exponential backoff. Default 1000 ms. */
  reconnectTimeout?: number;
  /** Retry a pending automatic reconnect immediately when the document becomes visible. Default false. */
  reconnectOnVisible?: boolean;
  /** Idle time in milliseconds before sending a ping; sent and received messages restart it. */
  pingInterval?: number;
  /** @deprecated Use `pingInterval`: this value is the idle interval before a ping, not a reply timeout. */
  pingTimeout?: number;
  pongTimeout?: number;
  waitConnectionTimeout?: number;
  debug?: boolean;
}

// crypto.randomUUID exists only in secure contexts; getRandomValues also works on plain http pages.
const createId = (): string => typeof crypto.randomUUID === "function"
  ? crypto.randomUUID()
  : Array.from(crypto.getRandomValues(new Uint8Array(16)), byte => byte.toString(16).padStart(2, "0")).join("");

export interface DarkWsRequest<TPayload = unknown> {
  id: string;
  action: string;
  data?: TPayload;
}

export interface DarkWsRetryOptions {
  /** Additional attempts after ConnectionClosedError. Default 0; use only for idempotent actions. */
  connectionClosed?: number;
  /** Additional attempts after RequestTimeoutError. Default 0; use only for idempotent actions. */
  timeout?: number;
  /** Maximum random delay before each retry, in milliseconds. Default 0. */
  jitter?: number;
}

export interface DarkWsRequestOptions {
  /** Cancel this operation locally, including connection waits and retry delays. */
  signal?: AbortSignal;
  /** Reject a successful response with no data field. Explicit null is accepted. */
  requireData?: boolean;
  /** Reply timeout per attempt, 0 to 2147483647 ms. Defaults to requestTimeout; 0 disables it. */
  timeout?: number;
  retry?: DarkWsRetryOptions;
}

// Result decoding is outside the transport retry policy and error counters.
class ResultError extends Error {
  constructor(readonly failure: Error) { super(failure.message); }
}

interface ResponseMessage {
  id: string;
  action?: string;
  data?: unknown;
  error?: string;
}

interface RequestResolver {
  signal?: AbortSignal;
  removeAbort?: () => void;
  requireData?: boolean;
  request: DarkWsRequest;
  sent: boolean;
  control?: boolean;
  socket?: WebSocket;
  timeout?: ReturnType<typeof setTimeout>;
  resolve: (value: unknown) => void;
  reject: (error: Error) => void;
}

interface ConnectionWaiter {
  resolve: (socket: WebSocket) => void;
  reject: (error: Error) => void;
  timeout: ReturnType<typeof setTimeout>;
}

type AsyncHandler = (data: unknown, signal: AbortSignal) => Promise<void>;
interface Subscription {
  handler: AsyncHandler;
  queue: unknown[];
  delivery?: AbortController;
}

export class ErrorResponse<TData = unknown> extends Error {
  constructor(
    error: string,
    public readonly data: TData,
    public readonly request: DarkWsRequest,
  ) {
    super(error);
    this.name = "ErrorResponse";
  }
}

export class ConnectionClosedError extends Error {
  /** sent means at least one attempt was accepted by WebSocket.send, not that the server acknowledged it. */
  constructor(message: string, public readonly sent = false) {
    super(message);
    this.name = "ConnectionClosedError";
  }
}

export class RequestTimeoutError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "RequestTimeoutError";
  }
}

export default class DarkWs {
  static readonly LOG_PREFIX = "[DarkWs]";

  /** Creates a facade that builds its client on first use and connects it on the first request or subscription. */
  static lazy(options: DarkWsOptions | (() => DarkWsOptions)): LazyDarkWs {
    return new LazyDarkWs(options);
  }

  private readonly listeners: {
    [K in keyof DarkWsEvents]: ((...args: DarkWsEvents[K]) => void)[]
  } = {
    stateChanged: [],
    open: [],
    sessionRestoreFailed: [],
    close: [],
    error: [],
    clientError: [],
    message: [],
    send: [],
  };

  private readonly requests = new Map<string, RequestResolver>();
  private controlTail: Promise<void> = Promise.resolve();
  private controlRequest?: RequestResolver;
  private readonly connectionWaiters = new Set<ConnectionWaiter>();
  private readonly retryTimers = new Map<ReturnType<typeof setTimeout>, (message: string) => void>();
  private closeGeneration = 0;
  private pendingOperations = 0;
  private readonly options: Required<Pick<DarkWsOptions,
    "reconnect" | "reconnectTimeout" | "requestTimeout" | "controlTimeout" | "pongTimeout" |
    "waitConnectionTimeout" | "maxPendingRequests" | "sendTimeout" | "closeTimeout" |
    "maxMessageSizeBytes" | "notificationQueueCapacity" | "requireAuthentication" |
    "requirePong" | "strictProtocol" | "debug">> & DarkWsOptions;
  private readonly pingInterval: number;
  private socket?: WebSocket;
  private reconnectAttempts = 0;
  private reconnectTimer?: ReturnType<typeof setTimeout>;
  private pingTimer?: ReturnType<typeof setTimeout>;
  private pongTimer?: ReturnType<typeof setTimeout>;
  private connecting = false;
  private ready = false;
  private automaticAuthentication = true;
  private authenticationVersion = 0;
  private readonly asyncHandlers = new Map<string, Set<Subscription>>();
  private syncSubscriptions = 0;
  private stopped = false;
  private currentState: DarkWsState = "disconnected";
  private readonly counters = {
    connectionAttempts: 0, connections: 0, reconnections: 0, requests: 0, requestErrors: 0,
    retries: 0, responseTimeouts: 0, notifications: 0, subscriptionOverflows: 0, backgroundErrors: 0, droppedErrors: 0,
  };

  public get state(): DarkWsState { return this.currentState; }

  public stats(): DarkWsStats {
    let subscriptions = this.syncSubscriptions;
    for (const group of this.asyncHandlers.values()) subscriptions += group.size;
    return { ...this.counters, state: this.state, pendingRequests: this.pendingOperations, subscriptions };
  }

  private log(event: string, fields: Record<string, string>): void {
    try { this.options.logger?.(event, fields); } catch { /* Diagnostics cannot interrupt delivery. */ }
  }

  private transition(state: DarkWsState): void {
    const previous = this.state;
    if (previous === state) return;
    this.currentState = state;
    if (state === "connected") {
      this.counters.connections++;
      if (previous === "reconnecting") this.counters.reconnections++;
    }
    this.log("darkws.client.state", { previous, state });
    this.emit("stateChanged", state, previous);
  }
  private closedByClient = false;
  private disposed = false;
  private readonly visibilityDocument?: Document;
  private readonly onVisibilityChange = (): void => {
    if (this.visibilityDocument?.visibilityState === "visible" && this.reconnectTimer !== undefined) {
      this.clearReconnectTimer();
      this.tryConnect();
    }
  };

  constructor(options: DarkWsOptions) {
    this.options = {
      ...options,
      reconnect: options.reconnect ?? true,
      reconnectTimeout: options.reconnectTimeout ?? 1000,
      reconnectOnVisible: options.reconnectOnVisible ?? false,
      requestTimeout: options.requestTimeout ?? 60000,
      sendTimeout: options.sendTimeout ?? 30000,
      closeTimeout: options.closeTimeout ?? 5000,
      requireAuthentication: options.requireAuthentication ?? Boolean(options.authenticationToken),
      strictProtocol: options.strictProtocol ?? true,
      requirePong: options.requirePong ?? true,
      maxMessageSizeBytes: options.maxMessageSizeBytes ?? 1024 * 1024,
      notificationQueueCapacity: options.notificationQueueCapacity ?? 256,
      pongTimeout: options.pongTimeout ?? 30000,
      waitConnectionTimeout: options.waitConnectionTimeout ?? 30000,
      debug: options.debug ?? false,
      controlTimeout: options.controlTimeout ?? 30000,
      maxPendingRequests: options.maxPendingRequests ?? 256,
    };
    if (!Number.isSafeInteger(this.options.maxPendingRequests) || this.options.maxPendingRequests <= 0) {
      throw new RangeError("maxPendingRequests must be a positive safe integer");
    }
    this.pingInterval = options.pingInterval ?? options.pingTimeout ?? 30000;
    if (this.options.requireAuthentication && !options.authenticationToken) {
      throw new TypeError("requireAuthentication needs an authenticationToken provider");
    }
    const { notificationQueueCapacity: capacity, maxMessageSizeBytes: bytes } = this.options;
    if (!Number.isSafeInteger(capacity) || capacity < 1 || !Number.isSafeInteger(bytes) || bytes < 0) {
      throw new RangeError("Invalid notification queue capacity or message size limit");
    }
    for (const key of ["reconnectTimeout", "requestTimeout", "controlTimeout", "pongTimeout", "waitConnectionTimeout", "sendTimeout", "closeTimeout"] as const) {
      const value = this.options[key];
      if (!Number.isFinite(value) || value < 0 || value > 2147483647) {
        throw new RangeError(`${key} must be between 0 and 2147483647 ms`);
      }
    }
    if (!Number.isFinite(this.pingInterval) || this.pingInterval <= 0 || this.pingInterval > 2147483647) {
      throw new RangeError("pingInterval must be greater than 0 and at most 2147483647 ms");
    }
    if (options.reconnectOnVisible && typeof document !== "undefined") {
      this.visibilityDocument = document;
      this.visibilityDocument.addEventListener("visibilitychange", this.onVisibilityChange);
    }
  }

  public get closing(): boolean {
    return this.socket?.readyState === WebSocket.CLOSING;
  }

  public get closed(): boolean {
    return !this.socket || this.socket.readyState === WebSocket.CLOSED;
  }

  public get connected(): boolean {
    return this.socket?.readyState === WebSocket.OPEN;
  }

  public get pendingRequestCount(): number {
    return this.pendingOperations;
  }

  /** Wait for session readiness without cancelling other callers when the signal aborts. */
  public async connectAsync(signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    this.connect();
    await this.waitForConnection(signal);
  }

  /** Whether the native event belongs to the currently assigned socket, regardless of its ready state. */
  public isCurrentSocket(event: Event): boolean {
    return this.socket !== undefined && event.target === this.socket;
  }

  public connect(): this {
    this.assertNotDisposed();
    this.closedByClient = false;
    this.stopped = false;
    // An open or opening socket is kept; reconnect() replaces an opening one deliberately.
    if (this.socket && (
      this.socket.readyState === WebSocket.OPEN ||
      this.socket.readyState === WebSocket.CONNECTING
    )) {
      return this;
    }
    if (this.options.beforeConnect) {
      if (!this.connecting) {
        this.connecting = true;
        void this.connectAfterHook();
      }
      return this;
    }
    return this.openConnection();
  }

  /** Connects now, skipping a pending backoff. An open socket is kept; one still connecting is replaced. */
  public reconnect(): void {
    this.assertNotDisposed();
    if (this.socket?.readyState === WebSocket.OPEN) {
      return;
    }
    this.reconnectAttempts = 0;
    this.clearReconnectTimer();
    // A connect attempt can hang for half a minute when its packets were dropped, as Android does for a
    // background page. Requests waiting for the connection go out on the new socket.
    const stale = this.socket?.readyState === WebSocket.CONNECTING ? this.socket : undefined;
    if (stale) {
      this.socket = undefined;
      stale.close();
    }
    this.connect();
  }

  public on<K extends keyof DarkWsEvents>(
    event: K,
    callback: (...args: DarkWsEvents[K]) => void,
  ): () => void {
    this.listeners[event].push(callback);
    return () => this.off(event, callback);
  }

  public off<K extends keyof DarkWsEvents>(
    event: K,
    callback: (...args: DarkWsEvents[K]) => void,
  ): void {
    const index = this.listeners[event].indexOf(callback);
    if (index >= 0) {
      this.listeners[event].splice(index, 1);
    }
  }

  /** Subscribes to one exact broadcast action and returns an unsubscribe function. Omitted data is undefined. */
  public onAction<TData = unknown>(action: string, callback: (data: TData) => void): () => void {
    if (!action.trim()) throw new TypeError("Expected a nonblank action");
    const off = this.on("message", message => {
      const response = message as ResponseMessage;
      if (response.action === action) callback(response.data as TData);
    });
    this.syncSubscriptions++;
    let active = true;
    return () => {
      if (!active) return;
      active = false;
      if (!this.disposed) this.syncSubscriptions--;
      off();
    };
  }

  /** Run async callbacks in arrival order, outside the response path. */
  public onActionAsync<TData = unknown>(action: string, callback: (data: TData, signal: AbortSignal) => Promise<void>): () => void {
    if (!action.trim()) throw new TypeError("Expected a nonblank action");
    const sub: Subscription = { handler: (data, signal) => callback(data as TData, signal), queue: [] };
    const handlers = this.asyncHandlers.get(action) ?? new Set<Subscription>();
    handlers.add(sub);
    this.asyncHandlers.set(action, handlers);
    return () => this.unsubscribe(action, sub);
  }

  private unsubscribe(action: string, sub: Subscription): void {
    const group = this.asyncHandlers.get(action);
    if (!group?.delete(sub)) return;
    if (!group.size) this.asyncHandlers.delete(action);
    this.stopSubscription(sub);
  }

  private enqueue(action: string, data: unknown): void {
    const group = this.asyncHandlers.get(action);
    if (!group) return;
    for (const sub of [...group]) {
      if (!group.has(sub) || !this.ready) continue;
      if (sub.queue.length >= this.options.notificationQueueCapacity) {
        this.counters.subscriptionOverflows++;
        this.unsubscribe(action, sub);
        this.emit("clientError", new RangeError("Notification queue capacity exceeded for " + action));
        continue;
      }
      sub.queue.push(data);
      if (!sub.delivery) {
        sub.delivery = new AbortController();
        void this.deliver(sub, sub.delivery.signal);
      }
    }
  }

  private async deliver(sub: Subscription, signal: AbortSignal): Promise<void> {
    try {
      while (!signal.aborted && sub.queue.length) {
        try {
          await sub.handler(sub.queue.shift(), signal);
        } catch (error) {
          if (!signal.aborted) this.emit("clientError", this.asError(error));
        }
      }
    } finally {
      if (sub.delivery?.signal === signal) sub.delivery = undefined;
    }
  }

  private stopSubscription(sub: Subscription): void {
    sub.queue.length = 0;
    const previous = sub.delivery;
    sub.delivery = undefined;
    previous?.abort();
  }

  private stopDelivery(): void {
    this.ready = false;
    for (const group of this.asyncHandlers.values()) {
      for (const sub of group) this.stopSubscription(sub);
    }
  }

  /** Send a request with a fresh ID without registering a waiter or retry. */
  public async sendAction<T>(action: string, payload?: T, signal?: AbortSignal): Promise<void> {
    if (!action.trim()) throw new TypeError("Expected a nonblank action");
    signal?.throwIfAborted();
    const id = createId();
    const data = payload === undefined || !this.options.encodeData ? payload : this.options.encodeData(payload);
    await this.write(JSON.stringify({ id, action, data }), { id, action, data: payload }, signal);
  }

  public async send<T>(data: T, jsonify = true, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    const text = jsonify ? JSON.stringify(this.options.encodeData ? this.options.encodeData(data) : data) : String(data);
    if (!jsonify && (text.startsWith("auth:") || text === "logout")) throw new TypeError("Use authenticate or logout");
    await this.write(text, data, signal);
  }

  private async write(text: string, data: unknown, signal?: AbortSignal): Promise<void> {
    const socket = await this.waitForConnection(signal);
    if (this.options.sendTimeout && socket.bufferedAmount) await this.waitForBuffer(socket, this.options.sendTimeout, signal);
    signal?.throwIfAborted();
    this.assertSocketOpen(socket);
    socket.send(text);
    this.schedulePing();
    this.emit("send", data);
    this.debug("Data sent", data);
  }

  public request<TResult, TPayload = unknown>(
    action: string,
    payload?: TPayload,
    options?: number | DarkWsRequestOptions,
  ): Promise<TResult> {
    this.assertNotDisposed();
    return this.withRequestSlot(async () => {
      if (!action.trim()) throw new TypeError("Expected a nonblank action");
      if (this.stopped || this.closedByClient) throw new ConnectionClosedError("WebSocket connection was closed by the client");
      this.counters.requests++;
      try {
        return await this.requestWithRetry<TResult, TPayload>(action, payload, typeof options === "number" ? { timeout: options } : options ?? {});
      } catch (error) {
        if (error instanceof ResultError) throw error.failure;
        this.counters.requestErrors++;
        throw error;
      }
    });
  }

  private async withRequestSlot<TResult>(operation: () => Promise<TResult>): Promise<TResult> {
    if (this.pendingOperations >= this.options.maxPendingRequests) {
      throw new RangeError(`Pending request limit of ${this.options.maxPendingRequests} reached`);
    }
    this.pendingOperations++;
    try {
      return await operation();
    } finally {
      this.pendingOperations--;
    }
  }

  private async requestWithRetry<TResult, TPayload>(action: string, payload: TPayload | undefined, options: DarkWsRequestOptions): Promise<TResult> {
    const defaults = this.options.requestOptions?.(action) ?? {};
    const signal = options.signal ?? defaults.signal;
    const requireData = options.requireData ?? defaults.requireData;
    let connectionRetries = options.retry?.connectionClosed ?? defaults.retry?.connectionClosed ?? 0;
    let timeoutRetries = options.retry?.timeout ?? defaults.retry?.timeout ?? 0;
    const jitter = options.retry?.jitter ?? defaults.retry?.jitter ?? 0;
    const timeout = options.timeout ?? defaults.timeout;
    if (!Number.isSafeInteger(connectionRetries) || connectionRetries < 0 ||
        !Number.isSafeInteger(timeoutRetries) || timeoutRetries < 0 ||
        !Number.isFinite(jitter) || jitter < 0 || jitter > 2147483647) {
      throw new RangeError("Retry counts must be non-negative safe integers; jitter must be between 0 and 2147483647 ms");
    }
    if (timeout !== undefined && (!Number.isFinite(timeout) || timeout < 0 || timeout > 2147483647)) {
      throw new RangeError("timeout must be between 0 and 2147483647 ms");
    }

    const generation = this.closeGeneration;
    let sent = false;
    for (;;) {
      signal?.throwIfAborted();
      try {
        return await this.requestOnce<TResult, TPayload>(action, payload, timeout, signal, requireData);
      } catch (error) {
        if (error instanceof RequestTimeoutError) this.counters.responseTimeouts++;
        signal?.throwIfAborted();
        if (error instanceof ConnectionClosedError) sent ||= error.sent;
        if (error instanceof RequestTimeoutError) sent = true;
        const canRetry = !this.closedByClient && !this.disposed && generation === this.closeGeneration;
        if (canRetry && error instanceof ConnectionClosedError && connectionRetries > 0) connectionRetries--;
        else if (canRetry && error instanceof RequestTimeoutError && timeoutRetries > 0) timeoutRetries--;
        else throw error instanceof ConnectionClosedError ? new ConnectionClosedError(error.message, sent) : error;

        await new Promise<void>((resolve, reject) => {
          const cleanup = () => {
            signal?.removeEventListener("abort", abort);
            clearTimeout(timer);
            this.retryTimers.delete(timer);
          };
          const abort = () => {
            cleanup();
            reject(signal!.reason);
          };
          const timer = setTimeout(() => {
            cleanup();
            resolve();
          }, Math.random() * jitter);
          signal?.addEventListener("abort", abort, { once: true });
          this.retryTimers.set(timer, message => {
            cleanup();
            reject(new ConnectionClosedError(message, sent));
          });
        });
        if (generation !== this.closeGeneration) throw new ConnectionClosedError("Request retry cancelled because the client was closed", sent);
        this.counters.retries++;
        this.log("darkws.client.retry", { reason: error instanceof RequestTimeoutError ? "timeout" : "disconnected" });
        if (this.stopped) this.connect();
      }
    }
  }

  private requestOnce<TResult, TPayload>(action: string, payload: TPayload | undefined, timeoutMs?: number, signal?: AbortSignal, requireData?: boolean): Promise<TResult> {
    const request: DarkWsRequest<TPayload> = {
      id: createId(),
      action,
      ...(payload === undefined ? {} : { data: payload }),
    };

    return new Promise<TResult>((resolve, reject) => {
      const resolver: RequestResolver = {
        request,
        signal,
        requireData,
        sent: false,
        resolve: (value) => resolve(value as TResult),
        reject,
      };
      this.requests.set(request.id, resolver);
      if (signal) this.watchAbort(resolver, signal);
      void this.sendRequest(resolver, timeoutMs);
    });
  }

  private watchAbort(resolver: RequestResolver, signal: AbortSignal): void {
    const abort = () => {
      this.clearResolver(resolver.request.id, resolver);
      resolver.reject(signal.reason);
      if (resolver.control && resolver.sent && resolver.socket) {
        // A late text acknowledgement cannot be matched to a later command.
        this.rejectRequestsFor(resolver.socket);
        resolver.socket.close(1000);
      }
    };
    signal.addEventListener("abort", abort, { once: true });
    resolver.removeAbort = () => signal.removeEventListener("abort", abort);
  }

  public authenticate(token: string, signal?: AbortSignal): Promise<void> {
    if (!token.trim()) return Promise.reject(new TypeError("Token must not be empty; use logout() to sign out"));
    this.assertNotDisposed();
    const version = this.authenticationVersion;
    return this.withRequestSlot(async () => {
      signal?.throwIfAborted();
      await this.systemRequest("auth", "auth:" + token, undefined, signal);
      if (version === this.authenticationVersion) this.automaticAuthentication = true;
    });
  }

  public logout(signal?: AbortSignal): Promise<void> {
    this.assertNotDisposed();
    return this.withRequestSlot(() => {
      signal?.throwIfAborted();
      this.automaticAuthentication = false;
      this.authenticationVersion++;
      return this.systemRequest("logout", "logout", undefined, signal);
    });
  }

  private systemRequest(action: string, text: string, socket?: WebSocket, signal?: AbortSignal): Promise<void> {
    this.assertNotDisposed();
    // Session restore on a new socket runs before queued commands, so it cannot join their chain.
    const previous = socket ? Promise.resolve() : this.controlTail;
    const result = new Promise<void>((resolve, reject) => {
      const resolver: RequestResolver = {
        request: { id: createId(), action },
        signal,
        sent: false,
        control: true,
        resolve: () => resolve(),
        reject,
      };
      this.requests.set(resolver.request.id, resolver);
      if (signal) this.watchAbort(resolver, signal);
      void this.sendRequest(resolver, this.options.controlTimeout, { text, previous, socket });
    });
    // Cancelling a queued control must not let its successor bypass the command in flight.
    if (!socket) this.controlTail = Promise.all([previous, result.catch(() => {})]).then(() => {});
    return result;
  }

  public close(code = 1000): void {
    // Browsers accept only these codes and throw InvalidAccessError otherwise; check before any state changes.
    if (code !== 1000 && !(Number.isInteger(code) && code >= 3000 && code <= 4999)) {
      throw new RangeError("Close code must be 1000 or an integer from 3000 to 4999");
    }
    this.closedByClient = true;
    this.transition("disconnected");
    this.closeGeneration++;
    this.cancelRetries("WebSocket connection was closed by the client");
    this.stopDelivery();
    this.clearReconnectTimer();
    this.clearPingTimer();
    this.rejectConnectionWaiters(new ConnectionClosedError("WebSocket connection was closed by the client"));
    this.rejectAll(new ConnectionClosedError("WebSocket connection was closed by the client"));
    if (!this.socket || this.socket.readyState === WebSocket.CLOSED) {
      return;
    }
    this.socket.close(code, code === 1000 ? "Normal closure" : "");
  }

  /** Initiate close and bound the wait for the native event. Browsers cannot forcibly abort a socket. */
  public async closeAsync(code = 1000): Promise<void> {
    const socket = this.socket;
    this.close(code);
    if (!socket || socket.readyState === WebSocket.CLOSED) return;
    await new Promise<void>((resolve, reject) => {
      const off = this.on("close", event => {
        if (event.target !== socket) return;
        off();
        clearTimeout(timer);
        resolve();
      });
      const timer = setTimeout(() => {
        off();
        reject(new DOMException("WebSocket close timed out", "TimeoutError"));
      }, this.options.closeTimeout);
    });
  }

  public dispose(): void {
    if (this.disposed) {
      return;
    }
    this.disposed = true;
    this.closedByClient = true;
    this.closeGeneration++;
    this.cancelRetries("DarkWs client was disposed");
    this.stopDelivery();
    this.asyncHandlers.clear();
    this.syncSubscriptions = 0;
    this.listeners.message.length = 0;
    this.transition("closed");
    this.visibilityDocument?.removeEventListener("visibilitychange", this.onVisibilityChange);
    this.clearReconnectTimer();
    this.clearPingTimer();
    this.rejectConnectionWaiters(new ConnectionClosedError("DarkWs client was disposed"));
    this.rejectAll(new ConnectionClosedError("DarkWs client was disposed"));
    if (this.socket && this.socket.readyState !== WebSocket.CLOSED) {
      this.socket.close(1000, "Normal closure");
    }
    this.socket = undefined;
  }

  private async connectAfterHook(): Promise<void> {
    try {
      await this.options.beforeConnect?.();
      if (!this.disposed && !this.closedByClient) {
        this.openConnection();
      }
    } catch {
      this.scheduleReconnect();
    } finally {
      this.connecting = false;
    }
  }

  private openConnection(): this {
    if (this.options.canConnect && !this.options.canConnect()) {
      this.scheduleReconnect(100);
      return this;
    }

    this.clearReconnectTimer();
    const previous = this.socket;
    this.clearPingTimer();
    if (previous) {
      this.socket = undefined;
      this.stopDelivery();
      this.rejectRequestsFor(previous);
      previous.close();
    }

    this.counters.connectionAttempts++;
    const socket = new WebSocket(this.buildUrl());
    this.socket = socket;
    this.ready = false;
    socket.addEventListener("open", (event) => {
      if (socket !== this.socket) return;
      this.reconnectAttempts = 0;
      this.clearPingTimer();
      const provider = this.options.authenticationToken;
      if (provider && this.automaticAuthentication) void this.restoreSession(socket, event, provider);
      else this.markReady(socket, event);
    });
    socket.addEventListener("error", (event) => this.emit("error", event));
    socket.addEventListener("close", (event) => {
      if (socket === this.socket) this.lost();
      this.rejectRequestsFor(socket);
      this.emit("close", event);
    });
    socket.addEventListener("message", (event) => {
      // Queued messages from an old session must not settle controls or notify subscribers of the new one.
      if (socket !== this.socket || this.closedByClient || this.disposed) return;
      // Other traffic only satisfies the heartbeat in explicitly permissive mode.
      if (!this.options.requirePong || event.data === "pong") this.clearPongTimer();
      this.schedulePing();
      this.handleMessage(event);
    });
    if (this.state === "disconnected") this.transition("connecting");
    return this;
  }

  private buildUrl(): string {
    const protocol = this.options.secure ? "wss" : "ws";
    const host = this.options.host ?? globalThis.location?.host;
    if (!host) {
      throw new Error("DarkWs host is required outside a browser window");
    }
    const path = this.options.path.replace(/^\/+|\/+$/g, "");
    const queryValue = typeof this.options.query === "function"
      ? this.options.query()
      : this.options.query ?? {};
    const query = new URLSearchParams(queryValue).toString();
    return `${protocol}://${host}/${path}${query ? `?${query}` : ""}`;
  }

  // Queued requests are released only after the new socket carries the session, so none precedes auth.
  private async restoreSession(socket: WebSocket, event: Event, provider: NonNullable<DarkWsOptions["authenticationToken"]>): Promise<void> {
    try {
      const token = await provider();
      if (this.automaticAuthentication) {
        if (this.options.requireAuthentication && !token?.trim()) throw new Error("Missing authentication token");
        if (token?.trim()) await this.systemRequest("auth", "auth:" + token, socket);
      }
    } catch (error) {
      if (socket !== this.socket || socket.readyState !== WebSocket.OPEN) return;
      const failure = error instanceof Error ? error : new Error(String(error));
      this.rejectConnectionWaiters(failure);
      this.rejectAll(failure);
      this.emit("sessionRestoreFailed", failure, event);
      if (this.options.requireAuthentication && socket === this.socket) {
        this.close();
        return;
      }
    }
    if (socket === this.socket && socket.readyState === WebSocket.OPEN) this.markReady(socket, event);
  }

  private markReady(socket: WebSocket, event: Event): void {
    this.ready = true;
    this.schedulePing();
    this.transition("connected");
    if (!this.ready || socket !== this.socket) return;
    for (const waiter of this.connectionWaiters) {
      clearTimeout(waiter.timeout);
      waiter.resolve(socket);
    }
    this.connectionWaiters.clear();
    this.emit("open", event);
  }

  private async waitForConnection(signal?: AbortSignal): Promise<WebSocket> {
    this.assertNotDisposed();
    if (this.closedByClient || this.stopped) throw new ConnectionClosedError("WebSocket connection was closed by the client");
    if (this.closed && this.reconnectTimer === undefined) this.connect();
    signal?.throwIfAborted();
    if (this.ready && this.socket?.readyState === WebSocket.OPEN) {
      return this.socket;
    }
    return new Promise<WebSocket>((resolve, reject) => {
      const abort = () => {
        this.connectionWaiters.delete(waiter);
        clearTimeout(waiter.timeout);
        reject(signal!.reason);
      };
      const waiter: ConnectionWaiter = {
        resolve: socket => {
          signal?.removeEventListener("abort", abort);
          resolve(socket);
        },
        reject: error => {
          signal?.removeEventListener("abort", abort);
          reject(error);
        },
        timeout: setTimeout(() => {
          this.connectionWaiters.delete(waiter);
          waiter.reject(new ConnectionClosedError("WebSocket connection wait timeout"));
        }, this.options.waitConnectionTimeout),
      };
      this.connectionWaiters.add(waiter);
      signal?.addEventListener("abort", abort, { once: true });
    });
  }

  private rejectConnectionWaiters(error: Error): void {
    for (const waiter of this.connectionWaiters) {
      clearTimeout(waiter.timeout);
      waiter.reject(error);
    }
    this.connectionWaiters.clear();
  }

  private async waitForBuffer(socket: WebSocket, timeout: number, signal?: AbortSignal): Promise<void> {
    const deadline = performance.now() + timeout;
    while (socket.bufferedAmount > 0) {
      this.assertSocketOpen(socket);
      signal?.throwIfAborted();
      const remaining = deadline - performance.now();
      if (remaining <= 0) throw new DOMException("WebSocket send queue timed out", "TimeoutError");
      await new Promise(resolve => setTimeout(resolve, Math.min(10, Math.ceil(remaining))));
    }
  }

  private async sendRequest(resolver: RequestResolver, timeoutMs?: number, control?: { text: string; previous: Promise<void>; socket?: WebSocket }): Promise<void> {
    try {
      const socket = control?.socket ?? await this.waitForConnection(resolver.signal);
      resolver.socket = socket;
      if (control) await control.previous;
      if (this.options.sendTimeout && socket.bufferedAmount) await this.waitForBuffer(socket, this.options.sendTimeout, resolver.signal);
      if (!this.requests.has(resolver.request.id)) return;
      this.assertSocketOpen(socket);
      if (control) this.controlRequest = resolver;
      const request = resolver.request;
      const text = control ? control.text : JSON.stringify(this.options.encodeData && "data" in request
        ? { ...request, data: this.options.encodeData(request.data) } : request);
      if (!this.requests.has(request.id)) return;
      socket.send(text);
      this.schedulePing();
      resolver.sent = true;
      this.emit("send", resolver.request);
      if (!this.requests.has(resolver.request.id)) {
        return;
      }
      const timeout = timeoutMs ?? this.options.requestTimeout;
      if (timeout > 0) {
        resolver.timeout = setTimeout(() => {
          this.clearResolver(resolver.request.id, resolver);
          resolver.reject(new RequestTimeoutError("Request cancelled by timeout"));
          if (control) {
            // Text acknowledgements cannot be correlated after a timeout.
            this.rejectRequestsFor(socket);
            socket.close(1000);
          }
        }, timeout);
      }
    } catch (error) {
      const ambiguousSocket = control && this.controlRequest === resolver ? resolver.socket : undefined;
      this.clearResolver(resolver.request.id, resolver);
      resolver.reject(error instanceof ConnectionClosedError
        ? new ConnectionClosedError(error.message, resolver.sent || error.sent)
        : error instanceof Error ? error : new Error(String(error)));
      if (ambiguousSocket) {
        this.rejectRequestsFor(ambiguousSocket);
        ambiguousSocket.close(1000);
      }
    }
  }

  private asError(error: unknown): Error {
    return error instanceof Error ? error : new Error(String(error));
  }

  private failClient(error: Error): void {
    this.rejectConnectionWaiters(error);
    this.rejectAll(error);
    this.close();
    this.emit("clientError", error);
  }

  private handleMessage(event: MessageEvent): void {
    const limit = this.options.maxMessageSizeBytes;
    if (typeof event.data !== "string") {
      this.failClient(new TypeError("Expected a text message"));
      return;
    }
    // At most three UTF-8 bytes per UTF-16 code unit. Avoid encoding small messages twice.
    if (limit && event.data.length * 3 > limit &&
      (event.data.length > limit || new TextEncoder().encode(event.data).length > limit)) {
      this.failClient(new RangeError("Message size limit exceeded"));
      return;
    }
    if (event.data === "pong") return;
    if (event.data === "auth:success" || event.data === "auth:failed" || event.data === "logout:success") {
      const resolver = this.controlRequest;
      if (resolver && String(event.data).startsWith(resolver.request.action + ":")) {
        this.clearResolver(resolver.request.id, resolver);
        if (event.data === "auth:failed") resolver.reject(new ErrorResponse("auth:failed", undefined, resolver.request));
        else resolver.resolve(undefined);
      }
      return;
    }
    try {
      const response: unknown = JSON.parse(String(event.data));
      if (response === null || typeof response !== "object" || Array.isArray(response) ||
          !("id" in response) || typeof response.id !== "string") {
        throw new TypeError("Response must be an object with a string id");
      }
      if (response.id === "@auth") return;
      if (this.options.strictProtocol && "error" in response && typeof response.error !== "string") {
        throw new TypeError("Response error must be a string");
      }
      if (response.id === "@") {
        if (!("action" in response) || typeof response.action !== "string" || !response.action.trim() || "error" in response) {
          throw new TypeError("Broadcast must have a non-empty string action and no error");
        }
        if (!this.ready) return;
        this.counters.notifications++;
        const action = response.action;
        if ("data" in response && this.options.decodeData) {
          try {
            response.data = this.options.decodeData(response.data);
          } catch (error) {
            this.emit("clientError", this.asError(error));
            return;
          }
        }
        this.enqueue(action, "data" in response ? response.data : undefined);
        if (!this.closedByClient) this.emit("message", response, event);
        return;
      }
      const resolver = this.requests.get(response.id);
      if (!resolver || resolver.control) {
        return;
      }
      const data = "data" in response ? response.data : undefined;
      const error = "error" in response
        ? typeof response.error === "string"
          ? new ErrorResponse(response.error, data, resolver.request)
          : new TypeError("Response error must be a string")
        : undefined;
      this.clearResolver(response.id, resolver);
      if (error) resolver.reject(error);
      else if (resolver.requireData && !("data" in response)) resolver.reject(new ResultError(new TypeError("Missing response data")));
      else {
        try {
          resolver.resolve(this.options.decodeData && "data" in response ? this.options.decodeData(data) : data);
        } catch (error) {
          resolver.reject(new ResultError(this.asError(error)));
        }
      }
    } catch (error) {
      if (this.options.strictProtocol) this.failClient(this.asError(error));
      this.debug("Invalid message", error);
    }
  }

  private rejectRequestsFor(socket: WebSocket): void {
    for (const [id, resolver] of this.requests) {
      if (resolver.socket === socket) {
        this.clearResolver(id, resolver);
        resolver.reject(new ConnectionClosedError("Request cancelled because the WebSocket connection closed", resolver.sent));
      }
    }
  }

  private rejectAll(error: Error): void {
    for (const [id, resolver] of this.requests) {
      this.clearResolver(id, resolver);
      resolver.reject(error instanceof ConnectionClosedError ? new ConnectionClosedError(error.message, resolver.sent) : error);
    }
  }

  private cancelRetries(message: string): void {
    for (const [timer, reject] of this.retryTimers) {
      clearTimeout(timer);
      reject(message);
    }
    this.retryTimers.clear();
  }

  private clearResolver(id: string, resolver: RequestResolver): void {
    resolver.removeAbort?.();
    if (this.controlRequest === resolver) this.controlRequest = undefined;
    if (resolver.timeout) {
      clearTimeout(resolver.timeout);
    }
    this.requests.delete(id);
  }

  private scheduleReconnect(delay = this.getReconnectDelay()): void {
    if (this.reconnectTimer || !this.options.reconnect || this.disposed || this.closedByClient) {
      return;
    }
    this.reconnectAttempts++;
    this.reconnectTimer = setTimeout(() => {
      this.reconnectTimer = undefined;
      this.tryConnect();
    }, delay);
  }

  private tryConnect(): void {
    try {
      this.connect();
    } catch (error) {
      // A failing query() or WebSocket constructor must not end reconnecting: try again later.
      this.debug("Reconnect failed", error);
      this.scheduleReconnect();
    }
  }

  // The current socket is gone: reconnect, or fail waiters at once when nothing would open another socket.
  private lost(): void {
    this.stopDelivery();
    this.clearPingTimer();
    if (this.closedByClient || this.disposed) return;
    this.counters.backgroundErrors++;
    this.log("darkws.client.error", { reason: "disconnected" });
    if (this.options.reconnect) {
      this.transition("reconnecting");
      this.scheduleReconnect();
    } else {
      this.stopped = true;
      this.transition("disconnected");
      this.rejectConnectionWaiters(new ConnectionClosedError("WebSocket connection closed and reconnect is disabled"));
    }
  }

  // A missing pong reveals a half-open connection that readyState still reports as open.
  private pongTimedOut(socket: WebSocket): void {
    this.pongTimer = undefined;
    if (socket !== this.socket) return;
    this.debug("Pong timeout");
    this.socket = undefined;
    this.ready = false;
    this.rejectRequestsFor(socket);
    socket.close(1000, "Pong timeout");
    this.lost();
  }

  private getReconnectDelay(): number {
    const ceiling = Math.min(
      this.options.reconnectTimeout * 2 ** Math.min(this.reconnectAttempts, 6),
      30000,
    );
    return ceiling / 2 + Math.random() * ceiling / 2;
  }

  private clearReconnectTimer(): void {
    if (this.reconnectTimer) {
      clearTimeout(this.reconnectTimer);
      this.reconnectTimer = undefined;
    }
  }

  private schedulePing(): void {
    // Activity postpones the next ping without extending an outstanding reply deadline.
    if (this.pingTimer !== undefined) clearTimeout(this.pingTimer);
    this.pingTimer = undefined;
    if (this.options.disableHeartbeat || this.disposed || !this.ready || !this.connected || this.closedByClient) return;
    this.pingTimer = setTimeout(() => {
      this.pingTimer = undefined;
      const socket = this.socket;
      if (socket?.readyState === WebSocket.OPEN && (!this.options.requirePong || this.pongTimer === undefined)) {
        socket.send("ping");
        if (this.options.pongTimeout > 0 && this.pongTimer === undefined) {
          this.pongTimer = setTimeout(() => this.pongTimedOut(socket), this.options.pongTimeout);
        }
      }
      if (!this.disposed && this.connected && !this.closedByClient) {
        this.schedulePing();
      }
    }, this.pingInterval);
  }

  private clearPingTimer(): void {
    if (this.pingTimer !== undefined) {
      clearTimeout(this.pingTimer);
      this.pingTimer = undefined;
    }
    this.clearPongTimer();
  }

  private clearPongTimer(): void {
    if (this.pongTimer !== undefined) {
      clearTimeout(this.pongTimer);
      this.pongTimer = undefined;
    }
  }

  private emit<K extends keyof DarkWsEvents>(event: K, ...args: DarkWsEvents[K]): void {
    if (event === "clientError" || event === "sessionRestoreFailed") {
      this.counters.backgroundErrors++;
      this.log("darkws.client.error", { reason: event === "clientError" ? "client" : "authentication" });
    }
    for (const listener of [...this.listeners[event]]) {
      try {
        listener(...args);
      } catch (error) {
        this.debug(`Listener '${event}' failed`, error);
      }
    }
  }

  private assertNotDisposed(): void {
    if (this.disposed) {
      throw new ConnectionClosedError("DarkWs client was disposed");
    }
  }

  private assertSocketOpen(socket: WebSocket): void {
    this.assertNotDisposed();
    if (this.closedByClient || socket !== this.socket || socket.readyState !== WebSocket.OPEN) {
      throw new ConnectionClosedError("WebSocket connection closed before sending");
    }
  }

  private debug(...args: unknown[]): void {
    if (this.options.debug) {
      console.debug(DarkWs.LOG_PREFIX, ...args);
    }
  }
}

interface LazySubscription {
  // Set only for on(); onAction() subscriptions cannot be removed by off().
  event?: keyof DarkWsEvents;
  callback?: unknown;
  attach: (client: DarkWs) => () => void;
  detach?: () => void;
}

/** A client created on first use; subscriptions are kept by the facade and survive reset(). */
export class LazyDarkWs {
  private client?: DarkWs;
  private started = false;
  private readonly subscriptions: LazySubscription[] = [];

  constructor(private readonly options: DarkWsOptions | (() => DarkWsOptions)) {}

  /** The current client, created (without connecting) if needed. Close it through the facade. */
  public get instance(): DarkWs {
    if (!this.client) {
      const client = new DarkWs(typeof this.options === "function" ? this.options() : this.options);
      for (const subscription of this.subscriptions) subscription.detach = subscription.attach(client);
      this.client = client;
    }
    return this.client;
  }

  public async request<TResult, TPayload = unknown>(
    action: string,
    payload?: TPayload,
    options?: number | DarkWsRequestOptions,
  ): Promise<TResult> {
    if (typeof options === "object") options.signal?.throwIfAborted();
    return this.connected().request<TResult, TPayload>(action, payload, options);
  }

  public stats(): DarkWsStats { return this.instance.stats(); }

  public async sendAction<T>(action: string, payload?: T, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    return this.connected().sendAction(action, payload, signal);
  }

  public async send<T>(data: T, jsonify = true, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    return this.connected().send(data, jsonify, signal);
  }

  public async authenticate(token: string, signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    return this.connected().authenticate(token, signal);
  }

  public async logout(signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    return this.connected().logout(signal);
  }

  public on<K extends keyof DarkWsEvents>(
    event: K,
    callback: (...args: DarkWsEvents[K]) => void,
  ): () => void {
    return this.subscribe({ event, callback, attach: client => client.on(event, callback) });
  }

  public off<K extends keyof DarkWsEvents>(
    event: K,
    callback: (...args: DarkWsEvents[K]) => void,
  ): void {
    const subscription = this.subscriptions.find(item => item.event === event && item.callback === callback);
    if (subscription) this.unsubscribe(subscription);
  }

  public onAction<TData = unknown>(action: string, callback: (data: TData) => void): () => void {
    return this.subscribe({ attach: client => client.onAction(action, callback) });
  }

  public onActionAsync<TData = unknown>(action: string, callback: (data: TData, signal: AbortSignal) => Promise<void>): () => void {
    return this.subscribe({ attach: client => client.onActionAsync(action, callback) });
  }

  public get pendingRequestCount(): number {
    return this.client?.pendingRequestCount ?? 0;
  }

  public reconnect(): void {
    this.instance.reconnect();
    this.started = true;
  }

  /** Closes the client if it exists; the next request or subscription connects again. */
  public close(code = 1000): void {
    this.client?.close(code);
    this.started = false;
  }

  public async closeAsync(code = 1000): Promise<void> {
    this.started = false;
    await this.client?.closeAsync(code);
  }

  public async connectAsync(signal?: AbortSignal): Promise<void> {
    signal?.throwIfAborted();
    this.started = true;
    await this.instance.connectAsync(signal);
  }

  /**
   * Disposes the client, rejecting its pending requests, and re-reads the options on next use.
   * Subscriptions move to the new client, which connects at once if the old one was started;
   * `full` also drops them and leaves the facade idle.
   */
  public reset(full = false): void {
    const restart = this.started && !full;
    this.client?.dispose();
    this.client = undefined;
    this.started = false;
    if (full) this.subscriptions.length = 0;
    if (restart) this.connected();
  }

  private connected(): DarkWs {
    const client = this.instance;
    if (!this.started) {
      client.connect();
      this.started = true;
    }
    return client;
  }

  private subscribe(subscription: LazySubscription): () => void {
    const client = this.instance;
    this.subscriptions.push(subscription);
    subscription.detach = subscription.attach(client);
    this.connected();
    return () => this.unsubscribe(subscription);
  }

  private unsubscribe(subscription: LazySubscription): void {
    const index = this.subscriptions.indexOf(subscription);
    if (index < 0) return;
    this.subscriptions.splice(index, 1);
    subscription.detach?.();
  }
}
