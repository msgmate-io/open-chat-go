/**
 * Pure helpers for the voice-mode websocket stream (tracker #1902).
 *
 * The voice integration backend (`clients/integrations/voice_integration`)
 * accepts a text `audio_config` frame followed by binary PCM16LE frames on
 * `GET /api/v1/chats/{chat_uuid}/voice/sessions/{session_uuid}/ws`, and
 * publishes `voice_input_level`, `voice_audio_chunk`, `voice_session_state`,
 * `voice_error` and `voice_interrupted` events back to the client.
 *
 * Everything in this module is DOM-free so it can be unit tested in the
 * node-based vitest project.
 */

export const VOICE_AUDIO_ENCODING = "pcm_s16le";
export const VOICE_DEFAULT_SAMPLE_RATE = 16000;

/** Payload sent as the first (text) frame on the voice events socket. */
export interface VoiceAudioConfigMessage {
  type: "audio_config";
  encoding: typeof VOICE_AUDIO_ENCODING;
  sample_rate: number;
}

export function buildAudioConfigMessage(
  sampleRate: number = VOICE_DEFAULT_SAMPLE_RATE,
): VoiceAudioConfigMessage {
  const safeRate =
    Number.isFinite(sampleRate) && sampleRate > 0
      ? Math.round(sampleRate)
      : VOICE_DEFAULT_SAMPLE_RATE;
  return {
    type: "audio_config",
    encoding: VOICE_AUDIO_ENCODING,
    sample_rate: safeRate,
  };
}

/** Clamp a float sample to [-1, 1] and convert it to signed 16 bit PCM. */
export function floatToPcm16Sample(sample: number): number {
  const clamped = Math.max(-1, Math.min(1, Number.isFinite(sample) ? sample : 0));
  return clamped < 0
    ? Math.round(clamped * 32768)
    : Math.round(clamped * 32767);
}

/**
 * Convert mono float32 samples (Web Audio `getChannelData`) into a PCM16LE
 * buffer. The result always has an even byte length, which the backend
 * requires (`streamVoiceSessionEvents` rejects odd length frames).
 */
export function encodePcm16le(samples: Float32Array | number[]): ArrayBuffer {
  const length = samples.length;
  const pcm = new Int16Array(length);
  for (let i = 0; i < length; i += 1) {
    pcm[i] = floatToPcm16Sample(samples[i]);
  }
  return pcm.buffer as ArrayBuffer;
}

/** Root mean square of the given samples (0 when empty). */
export function computeRmsLevel(samples: Float32Array | number[]): number {
  if (samples.length === 0) {
    return 0;
  }
  let sumSquares = 0;
  for (let i = 0; i < samples.length; i += 1) {
    const sample = Math.max(-1, Math.min(1, samples[i]));
    sumSquares += sample * sample;
  }
  return Math.sqrt(sumSquares / samples.length);
}

/**
 * Convert an RMS value into a 0..1 display level. Microphone input is quiet,
 * so the raw RMS is amplified before clamping (mirrors the local meter).
 */
export function rmsToDisplayLevel(rms: number, gain = 4): number {
  if (!Number.isFinite(rms) || rms <= 0) {
    return 0;
  }
  return Math.min(1, Math.max(0, rms * gain));
}

/** Base64 helpers that work in the browser and under node (for tests). */
function base64Decode(encoded: string): string {
  const atobFn = (globalThis as { atob?: (input: string) => string }).atob;
  if (typeof atobFn === "function") {
    return atobFn(encoded);
  }
  // eslint-disable-next-line @typescript-eslint/no-var-requires
  const bufferCtor = (globalThis as { Buffer?: { from: (s: string, enc: string) => { toString: (enc: string) => string } } }).Buffer;
  if (bufferCtor) {
    return bufferCtor.from(encoded, "base64").toString("binary");
  }
  throw new Error("no base64 decoder available");
}

/** Decode a base64 audio chunk into its raw bytes (null on bad input). */
export function decodeBase64Audio(encoded: string): ArrayBuffer | null {
  try {
    const binary = base64Decode(encoded);
    const bytes = new Uint8Array(binary.length);
    for (let i = 0; i < binary.length; i += 1) {
      bytes[i] = binary.charCodeAt(i);
    }
    return bytes.buffer as ArrayBuffer;
  } catch {
    return null;
  }
}

/** Session states reported by the backend `voice_session_state` event. */
export type VoiceSessionState =
  | "idle"
  | "listening"
  | "transcribing"
  | "thinking"
  | "speaking"
  | "interrupted"
  | "closed"
  | "error";

const KNOWN_STATES: VoiceSessionState[] = [
  "idle",
  "listening",
  "transcribing",
  "thinking",
  "speaking",
  "interrupted",
  "closed",
  "error",
];

/** Normalise an arbitrary backend state string onto the known states. */
export function normaliseVoiceSessionState(raw: unknown): VoiceSessionState {
  const value = String(raw ?? "").trim().toLowerCase();
  if ((KNOWN_STATES as string[]).includes(value)) {
    return value as VoiceSessionState;
  }
  // Backends sometimes report compound names such as "listening_to_user".
  if (value.startsWith("listen")) return "listening";
  if (value.startsWith("transcri")) return "transcribing";
  if (value.startsWith("think") || value.startsWith("process")) return "thinking";
  if (value.startsWith("speak")) return "speaking";
  if (value.startsWith("interrupt")) return "interrupted";
  if (value.startsWith("clos") || value.startsWith("end")) return "closed";
  if (value.startsWith("error") || value.startsWith("fail")) return "error";
  return "idle";
}

/** Human readable label shown in the voice status badge. */
export function voiceStatusLabel(state: VoiceSessionState): string {
  switch (state) {
    case "listening":
      return "Listening…";
    case "transcribing":
      return "Transcribing…";
    case "thinking":
      return "Thinking…";
    case "speaking":
      return "Speaking…";
    case "interrupted":
      return "Interrupted";
    case "closed":
      return "Session ended";
    case "error":
      return "Error";
    default:
      return "Ready";
  }
}

/** Normalise the `voice_input_level` payload into a 0..1 display level. */
export function parseInputLevelPayload(content: unknown): number | null {
  const record = (content ?? {}) as Record<string, unknown>;
  const parsed = Number(record.level);
  if (!Number.isFinite(parsed)) {
    return null;
  }
  return Math.min(1, Math.max(0, parsed));
}

/** Extract the base64 audio payload from a `voice_audio_chunk` event. */
export function parseAudioChunkPayload(content: unknown): string | null {
  const record = (content ?? {}) as Record<string, unknown>;
  const candidates = [record.audio, record.audio_base64, record.chunk, record.data];
  for (const candidate of candidates) {
    if (typeof candidate === "string" && candidate.length > 0) {
      return candidate;
    }
  }
  return null;
}

/** Extract the transcript text from a partial/committed transcript event. */
export function parseTranscriptPayload(content: unknown): string {
  const record = (content ?? {}) as Record<string, unknown>;
  const raw = record.text ?? record.transcript ?? "";
  return String(raw ?? "").trim();
}

/**
 * Whether microphone frames should be forwarded to the backend in this state.
 * During thinking/speaking the assistant owns the turn, and after
 * interrupted/closed/error (ci#1932) capture must not keep streaming audio or
 * trigger new transcript commits. A normal reply returns to `listening`, which
 * resumes capture automatically.
 */
export function voiceStateAcceptsAudio(state: VoiceSessionState): boolean {
  return state === "idle" || state === "listening" || state === "transcribing";
}

/** States where local capture/playback must be stopped immediately. */
export function voiceStateStopsCapture(state: VoiceSessionState): boolean {
  return state === "interrupted" || state === "closed" || state === "error";
}

/**
 * Events that carry live microphone/assistant data become stale once the user
 * interrupted or ended the session and must not mutate the UI.
 */
export function shouldIgnoreStaleVoiceEvent(
  eventType: string,
  state: VoiceSessionState,
  interrupted: boolean,
): boolean {
  if (eventType === "voice_transcript_partial" || eventType === "voice_transcript_committed") {
    return interrupted || voiceStateStopsCapture(state);
  }
  if (eventType === "voice_input_level") {
    return interrupted || !voiceStateAcceptsAudio(state);
  }
  if (eventType === "voice_audio_chunk") {
    return interrupted || state === "closed" || state === "error";
  }
  return false;
}
