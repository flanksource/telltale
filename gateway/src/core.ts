// Runs cmd/gateway-wasm: reads requests to Cloudflare's API and judges them with Cedar.

export interface ApiRequest {
  method: string;
  target: string;
  body: unknown;
}

export interface Access {
  operation: string;
  resource: { type: string; id: string };
  key?: string;
  attachments?: string[];
  hostnames?: string[];
  /** Names of D1 databases, by ID. */
  databases?: Record<string, string>;
}

/** What a policy sees beside the access. */
export interface Details {
  groups: string[] | null;
  path: string;
  query: Record<string, string>;
  fields: string[] | null;
  body: Record<string, string>;
}

export interface Answer {
  unknown?: string;
  access?: Access;
  details?: Details;
  decision: { allow: boolean; rules?: string[] };
}

export interface Core {
  decide(account: string, request: ApiRequest, claims: Record<string, string>, databases?: Record<string, string>): Answer;
}

interface Exports {
  memory: WebAssembly.Memory;
  _initialize(): void;
  alloc(size: number): number;
  release(address: number): void;
  load(address: number, size: number): bigint;
  decide(address: number, size: number): bigint;
}

const encoder = new TextEncoder();
const decoder = new TextDecoder();
const BAD_DESCRIPTOR = 8;

export function loadCore(module: WebAssembly.Module, policy: string): Core {
  let core: Exports;
  const memory = () => core.memory.buffer;
  const system = wasi(memory);
  // Go asks for files it was never given; "no such descriptor" is the answer.
  const imports = Object.fromEntries(
    WebAssembly.Module.imports(module).map(({ name }) => [name, system[name] ?? (() => BAD_DESCRIPTOR)]),
  );
  core = new WebAssembly.Instance(module, { wasi_snapshot_preview1: imports }).exports as unknown as Exports;
  core._initialize();

  const call = (name: "load" | "decide", text: string): Answer => {
    const bytes = encoder.encode(text);
    const address = core.alloc(bytes.length);
    new Uint8Array(memory(), address, bytes.length).set(bytes);
    const packed = BigInt.asUintN(64, core[name](address, bytes.length));
    const answered = Number(packed >> 32n);
    const answer = JSON.parse(
      decoder.decode(new Uint8Array(memory(), answered, Number(packed & 0xffffffffn))),
    ) as Answer & { error?: string };
    core.release(address);
    core.release(answered);
    if (answer.error) throw new Error(`gateway core ${name}: ${answer.error}`);
    return answer;
  };

  call("load", policy);
  return {
    decide: (account, request, claims, databases = {}) => call("decide", JSON.stringify({ account, request, claims, databases })),
  };
}

// The part of WASI that Go's runtime needs. There are no files, arguments or variables.
function wasi(memory: () => ArrayBuffer): Record<string, (...args: number[]) => number> {
  const view = () => new DataView(memory());
  let slept = 0n;
  const none = (count: number, size: number) => {
    view().setUint32(count, 0, true);
    view().setUint32(size, 0, true);
    return 0;
  };
  return {
    args_sizes_get: none,
    args_get: () => 0,
    environ_sizes_get: none,
    environ_get: () => 0,
    sched_yield: () => 0,
    clock_time_get: (_clock, _precision, out) => {
      view().setBigUint64(out, BigInt(Date.now()) * 1_000_000n + slept, true);
      return 0;
    },
    random_get: (address, size) => {
      crypto.getRandomValues(new Uint8Array(memory(), address, size));
      return 0;
    },
    // A Worker's clock stands still while it computes, so sleeping moves Go's clock on instead.
    poll_oneoff: (subscriptions, events, count, out) => {
      for (let i = 0; i < count; i++) {
        const subscription = subscriptions + i * 48;
        const event = events + i * 32;
        const kind = view().getUint8(subscription + 8);
        if (kind === 0) slept += view().getBigUint64(subscription + 24, true);
        view().setBigUint64(event, view().getBigUint64(subscription, true), true);
        view().setUint16(event + 8, 0, true);
        view().setUint8(event + 10, kind);
      }
      view().setUint32(out, count, true);
      return 0;
    },
    fd_write: (_descriptor, vectors, count, out) => {
      let written = 0;
      let text = "";
      for (let i = 0; i < count; i++) {
        const size = view().getUint32(vectors + i * 8 + 4, true);
        text += decoder.decode(new Uint8Array(memory(), view().getUint32(vectors + i * 8, true), size));
        written += size;
      }
      console.error(text);
      view().setUint32(out, written, true);
      return 0;
    },
    proc_exit: (code) => {
      throw new Error(`gateway core exited with ${code}`);
    },
  };
}
