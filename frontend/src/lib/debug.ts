/**
 * Opt-in frontend debug logging.
 *
 * Enabled when the URL has `debug=1` or `wailsDebug=1`, when
 * `localStorage["skyfiles.debug"]` is truthy, or when
 * `window.__SKYFILES_DEBUG__` is set. When disabled (the production default)
 * `debugLog` is a no-op with negligible overhead.
 *
 * Debug logs must never include file contents, credentials, tokens, or
 * secret-bearing URLs: callers pass summaries (counts, key names, sizes,
 * error codes) and `redactForDebug` strips secret-looking substrings from
 * free-form text such as error messages.
 */

type DebugWindow = Window & { __SKYFILES_DEBUG__?: unknown };

const TRUTHY = new Set(['1', 'true', 'yes', 'on']);

function isTruthyValue(value: string | null | undefined): boolean {
  return value !== null && value !== undefined && TRUTHY.has(value.trim().toLowerCase());
}

/** True when frontend debug logging is enabled via URL, storage, or window flag. */
export function isDebugEnabled(): boolean {
  try {
    const w = window as DebugWindow;
    if (w.__SKYFILES_DEBUG__) return true;
  } catch {
    /* no window (tests/SSR) — fall through to the other checks */
  }
  try {
    const params = new URLSearchParams(window.location.search);
    if (isTruthyValue(params.get('debug')) || isTruthyValue(params.get('wailsDebug'))) return true;
  } catch {
    /* location unavailable — fall through */
  }
  try {
    if (isTruthyValue(window.localStorage.getItem('skyfiles.debug'))) return true;
  } catch {
    /* storage unavailable (privacy mode) — treat as disabled */
  }
  return false;
}

/**
 * Strips secret-looking substrings from free-form debug text: bearer/basic
 * credentials, token/password/secret form values, and long hex media tokens.
 */
export function redactForDebug(text: string): string {
  return text
    .replace(/(authorization\s*[:=]\s*(?:bearer|basic)\s+)[^\s",;]+/gi, '$1***')
    .replace(/\b(bearer\s+)[^\s",;]+/gi, '$1***')
    .replace(/\b(access_token|refresh_token|client_secret|token|password|secret|secretKey|accessKey)=([^&\s"';]+)/gi, '$1=***')
    .replace(/("(?:access_token|refresh_token|client_secret|token|password|secret|secretKey|accessKey)"\s*:\s*")[^"]*(")/gi, '$1***$2')
    .replace(/(\/(?:media|transcode)\/)[0-9a-fA-F]{16,}/gi, '$1***');
}

/**
 * Logs one debug line as `[skyfiles:<scope>] <message>` via console.debug,
 * with optional structured details. No-ops when debug logging is disabled.
 */
export function debugLog(scope: string, message: string, details?: unknown): void {
  if (!isDebugEnabled()) return;
  try {
    const line = `[skyfiles:${scope}] ${message}`;
    if (details !== undefined) {
      console.debug(line, details);
    } else {
      console.debug(line);
    }
  } catch {
    /* console may be unavailable in some webviews — never throw from logging */
  }
}

export interface ArgsSummary {
  kind: string;
  keys?: string[];
  length?: number;
  size?: number;
}

/**
 * Summarizes RPC arguments for debug logging without values: object key
 * names only, array lengths, or string/binary sizes. Never returns field
 * values, file contents, or credentials.
 */
export function summarizeArgs(args: unknown): ArgsSummary {
  if (args === null || args === undefined) return { kind: 'null' };
  if (Array.isArray(args)) return { kind: 'array', length: args.length };
  if (typeof args === 'string') return { kind: 'string', size: args.length };
  if (args instanceof Uint8Array) return { kind: 'bytes', size: args.byteLength };
  if (typeof args === 'object') {
    return { kind: 'object', keys: Object.keys(args as Record<string, unknown>) };
  }
  return { kind: typeof args };
}
