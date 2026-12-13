/**
 * A Server-Sent Events reader over fetch. The browser's EventSource cannot
 * send an Authorization header, and the access token must not go in the URL
 * (it would land in proxy logs), so the live tail reads the stream directly.
 */

export interface SSEMessage {
  event: string;
  data: string;
}

/** Incremental parser: feed it text chunks, it returns complete messages. */
export class SSEParser {
  private buf = "";

  push(chunk: string): SSEMessage[] {
    this.buf += chunk.replace(/\r\n?/g, "\n");
    const out: SSEMessage[] = [];
    let idx: number;
    while ((idx = this.buf.indexOf("\n\n")) >= 0) {
      const block = this.buf.slice(0, idx);
      this.buf = this.buf.slice(idx + 2);
      let event = "message";
      const data: string[] = [];
      for (const line of block.split("\n")) {
        if (line === "" || line.startsWith(":")) continue; // comments are heartbeats
        const colon = line.indexOf(":");
        const field = colon < 0 ? line : line.slice(0, colon);
        let value = colon < 0 ? "" : line.slice(colon + 1);
        if (value.startsWith(" ")) value = value.slice(1);
        if (field === "event") event = value;
        else if (field === "data") data.push(value);
      }
      if (data.length > 0) out.push({ event, data: data.join("\n") });
    }
    return out;
  }
}

/** Reads an SSE response body, calling onMessage for each event, until the stream ends or signal aborts. */
export async function readSSE(body: ReadableStream<Uint8Array>, onMessage: (m: SSEMessage) => void, signal: AbortSignal): Promise<void> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  const parser = new SSEParser();
  const abort = () => void reader.cancel().catch(() => undefined);
  signal.addEventListener("abort", abort);
  try {
    for (;;) {
      const { value, done } = await reader.read();
      if (done) return;
      for (const m of parser.push(decoder.decode(value, { stream: true }))) onMessage(m);
    }
  } finally {
    signal.removeEventListener("abort", abort);
  }
}
