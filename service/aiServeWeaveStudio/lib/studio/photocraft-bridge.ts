/**
 * PhotocraftBridge speaks the host-bridge protocol of the embedded PhotoCraft
 * editor (third_party/photocraft/apps/photocraft-web/src/host_bridge.rs). The
 * page owns the iframe and the window "message" listener; it hands every
 * message that came from the frame, same origin, to receive().
 *
 * PhotocraftBridge 实现嵌入式 PhotoCraft 编辑器的宿主桥协议
 * （third_party/photocraft/apps/photocraft-web/src/host_bridge.rs）。页面持有 iframe 与
 * window 的 message 监听，把来自该 frame、同源的消息交给 receive()。
 */

export const PHOTOCRAFT_PROTOCOL = 1;

/** Where the editor is served, same origin; `embed=1` turns its bridge on. / 编辑器的同源地址，`embed=1` 开启宿主桥。 */
export const PHOTOCRAFT_URL = "/photocraft/index.html?embed=1";

const DEFAULT_TIMEOUT_MS = 120_000;

export type PhotocraftDocument = {
  index: number;
  name: string;
  width: number;
  height: number;
  dirty: boolean;
  active: boolean;
};

export type PhotocraftState = { documents: PhotocraftDocument[]; active: number | null };

export type PhotocraftCommand = {
  id: string;
  label: string;
  menu?: string;
  params?: string;
  enabled: boolean;
  disabledReason?: string | null;
  needsDocument?: boolean;
  keywords?: string;
};

export type PhotocraftExport = { name: string; mime: string; warnings: string[]; bytes: ArrayBuffer };

export type ExportFormat = "png" | "jpeg" | "webp";

/** A request the editor refused or could not answer. / 编辑器拒绝或无法应答的请求。 */
export class PhotocraftBridgeError extends Error {
  readonly code: string;
  constructor(code: string, message: string) {
    super(message);
    this.name = "PhotocraftBridgeError";
    this.code = code;
  }
}

/** The frame side: postMessage to the iframe's window, same origin. / 向 iframe 窗口同源 postMessage。 */
export type BridgeTarget = { post(message: unknown, transfer: Transferable[]): void };

type Pending = {
  resolve: (reply: { result: unknown; bytes?: ArrayBuffer }) => void;
  reject: (error: Error) => void;
  timer: ReturnType<typeof setTimeout>;
};

type Options = { timeoutMs?: number };

export class PhotocraftBridge {
  readonly ready: Promise<string>;
  private markReady!: (version: string) => void;
  private readonly pending = new Map<number, Pending>();
  private nextId = 1;
  private disposed = false;
  private readonly timeoutMs: number;
  private readonly target: BridgeTarget;

  constructor(target: BridgeTarget, options: Options = {}) {
    this.target = target;
    this.timeoutMs = options.timeoutMs ?? DEFAULT_TIMEOUT_MS;
    this.ready = new Promise((resolve) => {
      this.markReady = resolve;
    });
  }

  /**
   * Ask `hello` every intervalMs until the editor answers: its `ready` event
   * is sent once, possibly before this page listened. Returns a stop function.
   * 每隔 intervalMs 发送 `hello` 直到编辑器应答：`ready` 事件只发一次，可能早于本页开始监听。
   * 返回停止函数。
   */
  greet(intervalMs = 500): () => void {
    let done = false;
    const attempt = () => {
      if (done || this.disposed) return;
      const id = this.nextId++;
      // An unanswered hello (the editor still loading) is simply dropped on the next try.
      // 未应答的 hello（编辑器仍在加载）在下一次尝试时直接丢弃。
      const timer = setTimeout(() => this.pending.delete(id), intervalMs * 4);
      this.pending.set(id, {
        resolve: ({ result }) => {
          done = true;
          this.markReady(isRecord(result) && typeof result.version === "string" ? result.version : "");
        },
        reject: () => {},
        timer,
      });
      try {
        this.target.post({ pc: PHOTOCRAFT_PROTOCOL, id, method: "hello", params: {} }, []);
      } catch {
        // The frame has no document yet; try again. / frame 尚无文档，稍后重试。
      }
    };
    attempt();
    const interval = setInterval(() => (done ? clearInterval(interval) : attempt()), intervalMs);
    void this.ready.then(() => {
      done = true;
      clearInterval(interval);
    });
    return () => {
      done = true;
      clearInterval(interval);
    };
  }

  /** Feed one message from the frame. Anything not of this protocol is ignored. / 交给一条来自 frame 的消息，非本协议的忽略。 */
  receive(data: unknown): void {
    if (!isRecord(data) || data.pc !== PHOTOCRAFT_PROTOCOL) return;
    if (data.event === "ready") {
      this.markReady(typeof data.version === "string" ? data.version : "");
      return;
    }
    if (typeof data.id !== "number") return;
    const pending = this.pending.get(data.id);
    if (!pending) return;
    this.pending.delete(data.id);
    clearTimeout(pending.timer);
    if (data.ok === true) {
      pending.resolve({ result: data.result, bytes: data.bytes instanceof ArrayBuffer ? data.bytes : undefined });
      return;
    }
    const error = isRecord(data.error) ? data.error : {};
    pending.reject(new PhotocraftBridgeError(
      typeof error.code === "string" ? error.code : "unknown",
      typeof error.message === "string" ? error.message : "编辑器没有说明原因",
    ));
  }

  /**
   * Open image bytes as a new document. The buffer is transferred: the caller
   * can no longer read it.
   * 把图片字节作为新文档打开。缓冲区被转移，调用方之后不能再读它。
   */
  async open(name: string, bytes: ArrayBuffer): Promise<void> {
    await this.request("open", { name }, bytes);
  }

  /** Run one engine command on the active document. / 在当前文档上执行一条引擎命令。 */
  async dispatch(command: string, params: Record<string, unknown> = {}): Promise<unknown> {
    return (await this.request("dispatch", { command, params })).result;
  }

  async commands(): Promise<PhotocraftCommand[]> {
    const { result } = await this.request("commands", {});
    return Array.isArray(result) ? (result.filter(isCommand) as PhotocraftCommand[]) : [];
  }

  async state(): Promise<PhotocraftState> {
    const { result } = await this.request("state", {});
    if (!isRecord(result) || !Array.isArray(result.documents)) return { documents: [], active: null };
    return {
      documents: result.documents.filter(isRecord).map((d) => ({
        index: Number(d.index),
        name: String(d.name ?? ""),
        width: Number(d.width),
        height: Number(d.height),
        dirty: d.dirty === true,
        active: d.active === true,
      })),
      active: typeof result.active === "number" ? result.active : null,
    };
  }

  /** Export the active document, flattened. / 拼合导出当前文档。 */
  async export(format: ExportFormat = "png", quality?: number): Promise<PhotocraftExport> {
    const params: Record<string, unknown> = { format };
    if (quality !== undefined) params.quality = quality;
    const { result, bytes } = await this.request("export", params);
    if (!bytes || !isRecord(result)) throw new PhotocraftBridgeError("bad_reply", "编辑器没有返回图片");
    return {
      name: String(result.name ?? "image.png"),
      mime: String(result.mime ?? "image/png"),
      warnings: Array.isArray(result.warnings) ? result.warnings.map(String) : [],
      bytes,
    };
  }

  /** The host stored the export: the document no longer counts as unsaved. / 宿主已保存导出结果，文档不再算未保存。 */
  async markSaved(): Promise<void> {
    await this.request("markSaved", {});
  }

  /** Reject everything still waiting; later replies are ignored. / 拒绝所有等待中的请求，之后的应答忽略。 */
  dispose(): void {
    this.disposed = true;
    for (const [, pending] of this.pending) {
      clearTimeout(pending.timer);
      pending.reject(new PhotocraftBridgeError("closed", "编辑器已关闭"));
    }
    this.pending.clear();
  }

  private request(method: string, params: Record<string, unknown>, bytes?: ArrayBuffer): Promise<{ result: unknown; bytes?: ArrayBuffer }> {
    if (this.disposed) return Promise.reject(new PhotocraftBridgeError("closed", "编辑器已关闭"));
    const id = this.nextId++;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new PhotocraftBridgeError("timeout", "编辑器长时间没有响应"));
      }, this.timeoutMs);
      this.pending.set(id, { resolve, reject, timer });
      const message: Record<string, unknown> = { pc: PHOTOCRAFT_PROTOCOL, id, method, params };
      if (bytes) message.bytes = bytes;
      try {
        this.target.post(message, bytes ? [bytes] : []);
      } catch (error) {
        this.pending.delete(id);
        clearTimeout(timer);
        reject(error instanceof Error ? error : new Error(String(error)));
      }
    });
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isCommand(value: unknown): boolean {
  return isRecord(value) && typeof value.id === "string";
}
