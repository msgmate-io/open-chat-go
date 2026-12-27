import { describe, expect, it } from "vitest";
import {
  VOICE_AUDIO_ENCODING,
  VOICE_DEFAULT_SAMPLE_RATE,
  buildAudioConfigMessage,
  computeRmsLevel,
  decodeBase64Audio,
  encodePcm16le,
  floatToPcm16Sample,
  normaliseVoiceSessionState,
  parseAudioChunkPayload,
  parseInputLevelPayload,
  parseTranscriptPayload,
  rmsToDisplayLevel,
  shouldIgnoreStaleVoiceEvent,
  voiceStateAcceptsAudio,
  voiceStateStopsCapture,
  voiceStatusLabel,
} from "./voiceStream";

describe("voice audio config", () => {
  it("builds a pcm_s16le audio_config frame", () => {
    expect(buildAudioConfigMessage()).toEqual({
      type: "audio_config",
      encoding: VOICE_AUDIO_ENCODING,
      sample_rate: VOICE_DEFAULT_SAMPLE_RATE,
    });
    expect(buildAudioConfigMessage(48000).sample_rate).toBe(48000);
  });

  it("falls back to the default sample rate for invalid values", () => {
    expect(buildAudioConfigMessage(0).sample_rate).toBe(VOICE_DEFAULT_SAMPLE_RATE);
    expect(buildAudioConfigMessage(NaN).sample_rate).toBe(VOICE_DEFAULT_SAMPLE_RATE);
    expect(buildAudioConfigMessage(-1).sample_rate).toBe(VOICE_DEFAULT_SAMPLE_RATE);
  });
});

describe("float to PCM16LE", () => {
  it("clamps out-of-range samples", () => {
    expect(floatToPcm16Sample(2)).toBe(32767);
    expect(floatToPcm16Sample(-2)).toBe(-32768);
    expect(floatToPcm16Sample(NaN)).toBe(0);
    expect(floatToPcm16Sample(0)).toBe(0);
  });

  it("encodes an even-length little endian buffer", () => {
    const buffer = encodePcm16le(new Float32Array([0, 1, -1, 0.5]));
    expect(buffer.byteLength).toBe(8);
    expect(buffer.byteLength % 2).toBe(0);
    const view = new Int16Array(buffer);
    expect(view[0]).toBe(0);
    expect(view[1]).toBe(32767);
    expect(view[2]).toBe(-32768);
    expect(view[3]).toBe(Math.round(0.5 * 32767));
    // little endian: low byte first for +1.0 == 0x7FFF
    const bytes = new Uint8Array(buffer);
    expect(bytes[2]).toBe(0xff);
    expect(bytes[3]).toBe(0x7f);
  });

  it("handles an empty buffer", () => {
    expect(encodePcm16le(new Float32Array(0)).byteLength).toBe(0);
  });
});

describe("input level", () => {
  it("computes RMS and maps it into 0..1", () => {
    expect(computeRmsLevel([])).toBe(0);
    expect(computeRmsLevel([0, 0, 0, 0])).toBe(0);
    const rms = computeRmsLevel([0.25, -0.25, 0.25, -0.25]);
    expect(rms).toBeCloseTo(0.25, 6);
    expect(rmsToDisplayLevel(rms)).toBeCloseTo(1, 6);
    expect(rmsToDisplayLevel(0.05)).toBeCloseTo(0.2, 6);
    expect(rmsToDisplayLevel(1)).toBe(1);
    expect(rmsToDisplayLevel(NaN)).toBe(0);
    expect(rmsToDisplayLevel(-1)).toBe(0);
  });

  it("parses and clamps the voice_input_level payload", () => {
    expect(parseInputLevelPayload({ level: 0.4 })).toBe(0.4);
    expect(parseInputLevelPayload({ level: 3 })).toBe(1);
    expect(parseInputLevelPayload({ level: -3 })).toBe(0);
    expect(parseInputLevelPayload({ level: "0.2" })).toBe(0.2);
    expect(parseInputLevelPayload({})).toBeNull();
    expect(parseInputLevelPayload(null)).toBeNull();
  });
});

describe("base64 audio chunks", () => {
  it("decodes base64 into the raw bytes", () => {
    const decoded = decodeBase64Audio("AQID");
    expect(decoded).not.toBeNull();
    expect(Array.from(new Uint8Array(decoded as ArrayBuffer))).toEqual([1, 2, 3]);
  });

  it("returns null for invalid base64", () => {
    expect(decodeBase64Audio("%%%not base64%%%")).toBeNull();
  });

  it("extracts the audio payload from an event body", () => {
    expect(parseAudioChunkPayload({ audio: "AQID" })).toBe("AQID");
    expect(parseAudioChunkPayload({ audio_base64: "AQID" })).toBe("AQID");
    expect(parseAudioChunkPayload({ data: "AQID" })).toBe("AQID");
    expect(parseAudioChunkPayload({ audio: "" })).toBeNull();
    expect(parseAudioChunkPayload({})).toBeNull();
  });
});

describe("session state and transcripts", () => {
  it("normalises state names reported by the backend", () => {
    expect(normaliseVoiceSessionState("listening")).toBe("listening");
    expect(normaliseVoiceSessionState("SPEAKING")).toBe("speaking");
    expect(normaliseVoiceSessionState("listening_to_user")).toBe("listening");
    expect(normaliseVoiceSessionState("transcribing")).toBe("transcribing");
    expect(normaliseVoiceSessionState("processing")).toBe("thinking");
    expect(normaliseVoiceSessionState("unknown-state")).toBe("idle");
    expect(normaliseVoiceSessionState(undefined)).toBe("idle");
  });

  it("maps states to status labels", () => {
    expect(voiceStatusLabel("listening")).toBe("Listening…");
    expect(voiceStatusLabel("transcribing")).toBe("Transcribing…");
    expect(voiceStatusLabel("thinking")).toBe("Thinking…");
    expect(voiceStatusLabel("speaking")).toBe("Speaking…");
    expect(voiceStatusLabel("interrupted")).toBe("Interrupted");
    expect(voiceStatusLabel("error")).toBe("Error");
    expect(voiceStatusLabel("idle")).toBe("Ready");
  });

  it("extracts transcript text", () => {
    expect(parseTranscriptPayload({ text: " hello " })).toBe("hello");
    expect(parseTranscriptPayload({ transcript: "hi" })).toBe("hi");
    expect(parseTranscriptPayload({})).toBe("");
    expect(parseTranscriptPayload(null)).toBe("");
  });
});

describe("voice input gating (ci#1932)", () => {
  it("accepts microphone audio only while idle/listening/transcribing", () => {
    expect(voiceStateAcceptsAudio("idle")).toBe(true);
    expect(voiceStateAcceptsAudio("listening")).toBe(true);
    expect(voiceStateAcceptsAudio("transcribing")).toBe(true);
    expect(voiceStateAcceptsAudio("thinking")).toBe(false);
    expect(voiceStateAcceptsAudio("speaking")).toBe(false);
    expect(voiceStateAcceptsAudio("interrupted")).toBe(false);
    expect(voiceStateAcceptsAudio("closed")).toBe(false);
    expect(voiceStateAcceptsAudio("error")).toBe(false);
  });

  it("stops capture on interrupted, closed and error states", () => {
    expect(voiceStateStopsCapture("listening")).toBe(false);
    expect(voiceStateStopsCapture("speaking")).toBe(false);
    expect(voiceStateStopsCapture("interrupted")).toBe(true);
    expect(voiceStateStopsCapture("closed")).toBe(true);
    expect(voiceStateStopsCapture("error")).toBe(true);
  });

  it("ignores stale transcript and level events after interrupt/close", () => {
    expect(shouldIgnoreStaleVoiceEvent("voice_transcript_partial", "listening", false)).toBe(false);
    expect(shouldIgnoreStaleVoiceEvent("voice_transcript_committed", "listening", false)).toBe(false);
    expect(shouldIgnoreStaleVoiceEvent("voice_input_level", "listening", false)).toBe(false);
    expect(shouldIgnoreStaleVoiceEvent("voice_transcript_committed", "listening", true)).toBe(true);
    expect(shouldIgnoreStaleVoiceEvent("voice_transcript_partial", "interrupted", false)).toBe(true);
    expect(shouldIgnoreStaleVoiceEvent("voice_input_level", "interrupted", false)).toBe(true);
    expect(shouldIgnoreStaleVoiceEvent("voice_input_level", "thinking", false)).toBe(true);
    expect(shouldIgnoreStaleVoiceEvent("voice_audio_chunk", "closed", false)).toBe(true);
    expect(shouldIgnoreStaleVoiceEvent("voice_session_state", "interrupted", true)).toBe(false);
  });
});
