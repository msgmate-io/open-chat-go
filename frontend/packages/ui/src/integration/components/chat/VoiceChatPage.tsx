import { useEffect, useRef, useState } from "react";
import useSWR from "swr";
import { mutate } from "swr";
import { navigate } from "vike/client/router";
import { WebsocketHandler } from "../WebsocketHandler";
import { ChatBase } from "./ChatBase";
import { MessagesView } from "./MessagesView";
import { usePartialMessageStore } from "./PartialMessages";
import { fetcher } from "../../lib/utils";
import { Badge, Button, Card, CardContent, CardDescription, CardHeader, CardTitle } from "@open-chat-go/ui";
import {
  buildAudioConfigMessage,
  computeRmsLevel,
  decodeBase64Audio,
  encodePcm16le,
  parseAudioChunkPayload,
  parseInputLevelPayload,
  parseTranscriptPayload,
  shouldIgnoreStaleVoiceEvent,
  normaliseVoiceSessionState,
  voiceStateAcceptsAudio,
  voiceStateStopsCapture,
  voiceStatusLabel,
  rmsToDisplayLevel,
  type VoiceSessionState,
} from "./voiceStream";

type VoiceSessionResponse = {
  session_uuid: string;
  state: string;
  transport?: string;
};

type VoiceSessionStatus = {
  session_uuid: string;
  state: string;
  transport?: string;
  last_error?: string;
  started_at?: string;
  ended_at?: string;
};

type VoiceEventPayload = {
  type?: string;
  content?: Record<string, unknown>;
};

type ChatSummary = {
  partner?: {
    is_automated?: boolean;
    is_bot?: boolean;
    name?: string;
  };
};

function VoiceLevelIndicator({ level, connected }: { level: number; connected: boolean }) {
  const clamped = Math.max(0, Math.min(level, 1));
  const bars = Array.from({ length: 7 }, (_, idx) => {
    const phase = idx / 7;
    const intensity = Math.max(0, clamped - phase * 0.08);
    const height = 8 + Math.round(intensity * 38) + idx * 2;
    return { height, active: connected && intensity > 0.06 };
  });

  return (
    <div
      data-testid="voice-input-level"
      data-level={clamped.toFixed(3)}
      data-active={connected && clamped > 0 ? "true" : "false"}
      className="flex items-center gap-3 rounded-xl border border-border/70 bg-card px-3 py-2"
    >
      <div className="flex h-14 items-end justify-center gap-1.5">
        {bars.map((bar, idx) => (
          <span
            key={idx}
            data-testid={`voice-level-bar-${idx}`}
            className={`w-2 rounded-full transition-all duration-120 ${bar.active ? "bg-primary" : "bg-muted"}`}
            style={{ height: `${bar.height}px` }}
          />
        ))}
      </div>
      <div className="min-w-0 text-xs">
        <div className="font-medium text-foreground">Input level</div>
        <div className="text-muted-foreground">
          {connected ? `${Math.round(clamped * 100)}% (backend)` : "Not connected"}
        </div>
      </div>
    </div>
  );
}

function VoiceComposer({ chatUUID }: { chatUUID: string }) {
  const [sessionUUID, setSessionUUID] = useState("");
  const [sessionState, setSessionState] = useState("idle");
  const [connectionState, setConnectionState] = useState("idle");
  const [statusMessage, setStatusMessage] = useState("");
  const [lastError, setLastError] = useState("");
  const [isBusy, setIsBusy] = useState(false);
  const [wsConnected, setWsConnected] = useState(false);
  const [level, setLevel] = useState(0);
  const [localLevel, setLocalLevel] = useState(0);
  const [audioChunksPlayed, setAudioChunksPlayed] = useState(0);
  const [partialTranscript, setPartialTranscript] = useState("");
  const [committedTranscript, setCommittedTranscript] = useState("");
  const addPartialMessage = usePartialMessageStore((state) => state.addPartialMessage);
  const removePartialMessage = usePartialMessageStore((state) => state.removePartialMessage);

  const localStreamRef = useRef<MediaStream | null>(null);
  const captureContextRef = useRef<AudioContext | null>(null);
  const captureSourceRef = useRef<MediaStreamAudioSourceNode | null>(null);
  const captureProcessorRef = useRef<ScriptProcessorNode | null>(null);
  const captureGainRef = useRef<GainNode | null>(null);
  const eventsSocketRef = useRef<WebSocket | null>(null);
  const playbackContextRef = useRef<AudioContext | null>(null);
  const playbackSourcesRef = useRef<Set<AudioBufferSourceNode>>(new Set());
  const audioQueueRef = useRef<ArrayBuffer[]>([]);
  const queuePlayingRef = useRef(false);
  const sessionUUIDRef = useRef("");
  const commitProbeRef = useRef(0);
  const intentionalCloseRef = useRef(false);
  const sessionStateRef = useRef<VoiceSessionState>("idle");
  const interruptedRef = useRef(false);
  const interruptPendingRef = useRef(false);

  const clearVoiceDraft = () => {
    const scopedSession = sessionUUIDRef.current || undefined;
    removePartialMessage(chatUUID, scopedSession);
  };

  const upsertVoiceDraft = (text: string, scopedSessionUUID: string) => {
    const trimmed = text.trim();
    if (!trimmed) {
      removePartialMessage(chatUUID, scopedSessionUUID);
      return;
    }
    removePartialMessage(chatUUID, scopedSessionUUID);
    addPartialMessage(
      chatUUID,
      {
        text: trimmed,
        thoughts: [],
        meta_data: {
          input_mode: "voice",
          partial_sender: "user",
          voice_session_id: scopedSessionUUID,
          finished: false,
        },
        tool_calls: [],
      },
      scopedSessionUUID,
    );
  };

  const reconcileCommittedDraft = (text: string, scopedSessionUUID: string) => {
    const normalizedText = text.trim();
    if (!normalizedText) {
      removePartialMessage(chatUUID, scopedSessionUUID);
      return;
    }
    const probeID = ++commitProbeRef.current;
    const messagesKey = `/api/v1/chats/${encodeURIComponent(chatUUID)}/messages/list`;
    void (async () => {
      for (let attempt = 0; attempt < 12; attempt++) {
        if (probeID !== commitProbeRef.current) {
          return;
        }
        const page = (await mutate(messagesKey)) as { rows?: Array<Record<string, unknown>> } | undefined;
        const rows = Array.isArray(page?.rows) ? page.rows : [];
        const hasCommittedMessage = rows.some((row) => {
          const rowText = String(row?.text || "").trim();
          if (!rowText || rowText !== normalizedText) {
            return false;
          }
          const meta = (row?.meta_data || row?.metaData || {}) as Record<string, unknown>;
          const voiceSessionID = String(meta?.voice_session_id || "");
          return voiceSessionID === scopedSessionUUID;
        });
        if (hasCommittedMessage) {
          removePartialMessage(chatUUID, scopedSessionUUID);
          return;
        }
        await new Promise((resolve) => window.setTimeout(resolve, 250));
      }
      if (probeID === commitProbeRef.current) {
        removePartialMessage(chatUUID, scopedSessionUUID);
      }
    })();
  };

  const stopPlayback = () => {
    audioQueueRef.current = [];
    queuePlayingRef.current = false;
    for (const source of Array.from(playbackSourcesRef.current)) {
      try {
        source.stop();
      } catch {
        // Already stopped.
      }
    }
    playbackSourcesRef.current.clear();
    if (playbackContextRef.current) {
      try {
        void playbackContextRef.current.close();
      } catch {
        // Ignore cleanup failures.
      }
      playbackContextRef.current = null;
    }
  };

  const stopCapture = () => {
    if (captureProcessorRef.current) {
      captureProcessorRef.current.onaudioprocess = null;
      try {
        captureProcessorRef.current.disconnect();
      } catch {
        // Ignore cleanup failures.
      }
      captureProcessorRef.current = null;
    }
    if (captureSourceRef.current) {
      try {
        captureSourceRef.current.disconnect();
      } catch {
        // Ignore cleanup failures.
      }
      captureSourceRef.current = null;
    }
    if (captureGainRef.current) {
      try {
        captureGainRef.current.disconnect();
      } catch {
        // Ignore cleanup failures.
      }
      captureGainRef.current = null;
    }
    if (captureContextRef.current) {
      try {
        void captureContextRef.current.close();
      } catch {
        // Ignore cleanup failures.
      }
      captureContextRef.current = null;
    }
    if (localStreamRef.current) {
      for (const track of localStreamRef.current.getTracks()) {
        track.stop();
      }
      localStreamRef.current = null;
    }
    setLocalLevel(0);
  };

  const teardownVoiceRuntime = () => {
    if (eventsSocketRef.current) {
      eventsSocketRef.current.onclose = null;
      eventsSocketRef.current.onerror = null;
      eventsSocketRef.current.onmessage = null;
      eventsSocketRef.current.close();
      eventsSocketRef.current = null;
    }
    stopCapture();
    stopPlayback();
    setWsConnected(false);
    setLevel(0);
    setLocalLevel(0);
    setPartialTranscript("");
    clearVoiceDraft();
  };

  const updateSessionState = (raw: unknown, options?: { force?: boolean }): VoiceSessionState => {
    const normalized = normaliseVoiceSessionState(raw);
    if (
      !options?.force &&
      interruptedRef.current &&
      normalized !== "interrupted" &&
      normalized !== "closed" &&
      normalized !== "error"
    ) {
      // A late backend event must not resume the UI after an explicit interrupt.
      return normalized;
    }
    sessionStateRef.current = normalized;
    setSessionState(normalized);
    return normalized;
  };

  const applySessionState = (raw: unknown, options?: { force?: boolean }): VoiceSessionState => {
    const normalized = updateSessionState(raw, options);
    if (normalized === "interrupted") {
      interruptedRef.current = true;
    }
    if (voiceStateStopsCapture(normalized)) {
      if (normalized === "interrupted") {
        stopPlayback();
      }
      stopCapture();
      setLevel(0);
      setLocalLevel(0);
    }
    if (!voiceStateAcceptsAudio(normalized)) {
      setLevel(0);
    }
    return normalized;
  };

  const ensurePlaybackContext = (): AudioContext => {
    if (!playbackContextRef.current) {
      const AudioCtor = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
      playbackContextRef.current = new AudioCtor();
    }
    return playbackContextRef.current;
  };

  const drainAudioQueue = async () => {
    if (queuePlayingRef.current) {
      return;
    }
    const nextAudio = audioQueueRef.current.shift();
    if (!nextAudio) {
      return;
    }
    queuePlayingRef.current = true;
    try {
      const context = ensurePlaybackContext();
      if (context.state === "suspended") {
        await context.resume().catch(() => {});
      }
      const buffer = await context.decodeAudioData(nextAudio.slice(0));
      const source = context.createBufferSource();
      source.buffer = buffer;
      source.connect(context.destination);
      playbackSourcesRef.current.add(source);
      source.onended = () => {
        playbackSourcesRef.current.delete(source);
        queuePlayingRef.current = false;
        void drainAudioQueue();
      };
      source.start();
    } catch {
      queuePlayingRef.current = false;
      void drainAudioQueue();
    }
  };

  const enqueueAssistantAudio = (encodedBase64: string) => {
    const buffer = decodeBase64Audio(encodedBase64);
    if (!buffer || buffer.byteLength === 0) {
      return;
    }
    audioQueueRef.current.push(buffer);
    setAudioChunksPlayed((count) => count + 1);
    void drainAudioQueue();
  };

  const handleVoicePayload = (payload: VoiceEventPayload, scopedSessionUUID: string) => {
    const content = payload?.content || {};
    if (String(content?.session_id || "") !== scopedSessionUUID) {
      return;
    }
    const eventType = String(payload?.type || "");
    if (eventType === "voice_session_state") {
      const nextState = applySessionState(content?.state);
      if (nextState === "interrupted") {
        setStatusMessage("Voice session interrupted.");
      }
      const error = String(content?.last_error || "").trim();
      if (error) {
        setLastError(error);
        setStatusMessage(error);
      }
      return;
    }
    if (eventType === "voice_interrupted") {
      interruptedRef.current = true;
      stopPlayback();
      stopCapture();
      setLevel(0);
      setLocalLevel(0);
      updateSessionState("interrupted", { force: true });
      setStatusMessage("Voice session interrupted.");
      return;
    }
    const currentState = normaliseVoiceSessionState(sessionStateRef.current);
    if (shouldIgnoreStaleVoiceEvent(eventType, currentState, interruptedRef.current)) {
      if (eventType === "voice_input_level") {
        setLevel(0);
      }
      return;
    }
    switch (eventType) {
      case "voice_input_level": {
        const parsedLevel = parseInputLevelPayload(content);
        if (parsedLevel !== null) {
          setLevel(parsedLevel);
        }
        return;
      }
      case "voice_transcript_partial": {
        const text = parseTranscriptPayload(content);
        setPartialTranscript(text);
        upsertVoiceDraft(text, scopedSessionUUID);
        return;
      }
      case "voice_transcript_committed": {
        const text = parseTranscriptPayload(content);
        if (text) {
          setCommittedTranscript(text);
          upsertVoiceDraft(text, scopedSessionUUID);
          reconcileCommittedDraft(text, scopedSessionUUID);
          // The committed transcript is sent to the chat/LLM; stop local
          // microphone capture now so silence/echo cannot keep producing more
          // turns while the assistant is thinking or speaking (ci#1932).
          stopCapture();
          setLevel(0);
          setLocalLevel(0);
        }
        setPartialTranscript("");
        return;
      }
      case "voice_audio_chunk": {
        const encoded = parseAudioChunkPayload(content);
        if (encoded) {
          enqueueAssistantAudio(encoded);
        }
        return;
      }
      case "voice_error": {
        const message = String(content?.message || "Voice session error");
        setLastError(message);
        setStatusMessage(message);
        return;
      }
      default:
        return;
    }
  };

  const openVoiceSocket = (nextSessionUUID: string): Promise<WebSocket> => {
    return new Promise((resolve, reject) => {
      const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
      const wsURL = `${protocol}//${window.location.host}/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(nextSessionUUID)}/ws`;
      const ws = new WebSocket(wsURL);
      ws.binaryType = "arraybuffer";
      eventsSocketRef.current = ws;
      let settled = false;
      const timer = window.setTimeout(() => {
        if (!settled) {
          settled = true;
          reject(new Error("Timed out connecting voice websocket"));
        }
      }, 15000);
      ws.onopen = () => {
        if (settled) {
          return;
        }
        settled = true;
        window.clearTimeout(timer);
        setWsConnected(true);
        setConnectionState("connected");
        resolve(ws);
      };
      ws.onmessage = (event) => {
        if (typeof event.data !== "string") {
          return;
        }
        try {
          const payload = JSON.parse(event.data) as VoiceEventPayload;
          handleVoicePayload(payload, nextSessionUUID);
        } catch {
          // Ignore malformed event packets.
        }
      };
      ws.onerror = () => {
        if (!settled) {
          settled = true;
          window.clearTimeout(timer);
          reject(new Error("Voice websocket connection failed"));
          return;
        }
        setConnectionState("error");
        setStatusMessage("Voice connection error.");
        setLastError("Voice connection error");
      };
      ws.onclose = () => {
        if (eventsSocketRef.current === ws) {
          eventsSocketRef.current = null;
          setWsConnected(false);
        }
        if (!settled) {
          settled = true;
          window.clearTimeout(timer);
          reject(new Error("Voice websocket closed before connecting"));
          return;
        }
        if (!intentionalCloseRef.current && sessionUUIDRef.current === nextSessionUUID) {
          stopCapture();
          setLevel(0);
          setLocalLevel(0);
          setConnectionState("error");
          setLastError("Voice connection lost");
          setStatusMessage("Voice connection lost. End the session and try again.");
        }
      };
    });
  };

  const startCapture = async (ws: WebSocket) => {
    const stream = await navigator.mediaDevices.getUserMedia({
      audio: {
        echoCancellation: true,
        noiseSuppression: true,
        autoGainControl: true,
      },
    });
    if (interruptedRef.current || eventsSocketRef.current !== ws) {
      for (const track of stream.getTracks()) {
        track.stop();
      }
      return;
    }
    localStreamRef.current = stream;

    const AudioCtor = window.AudioContext || (window as unknown as { webkitAudioContext: typeof AudioContext }).webkitAudioContext;
    let context: AudioContext;
    try {
      context = new AudioCtor({ sampleRate: 16000 });
    } catch {
      context = new AudioCtor();
    }
    captureContextRef.current = context;
    await context.resume().catch(() => {});
    const sampleRate = Math.round(context.sampleRate || 16000);

    if (ws.readyState === WebSocket.OPEN) {
      ws.send(JSON.stringify(buildAudioConfigMessage(sampleRate)));
    }

    const source = context.createMediaStreamSource(stream);
    captureSourceRef.current = source;
    const processor = context.createScriptProcessor(2048, 1, 1);
    captureProcessorRef.current = processor;
    processor.onaudioprocess = (event) => {
      const input = event.inputBuffer.getChannelData(0);
      const currentState = normaliseVoiceSessionState(sessionStateRef.current);
      if (interruptedRef.current || !voiceStateAcceptsAudio(currentState)) {
        setLocalLevel(0);
        return;
      }
      const pcm = encodePcm16le(input);
      setLocalLevel(rmsToDisplayLevel(computeRmsLevel(input)));
      const socket = eventsSocketRef.current;
      if (socket && socket.readyState === WebSocket.OPEN) {
        socket.send(pcm);
      }
    };
    const silentGain = context.createGain();
    silentGain.gain.value = 0;
    captureGainRef.current = silentGain;
    source.connect(processor);
    processor.connect(silentGain);
    silentGain.connect(context.destination);
  };

  useEffect(() => {
    const onUnload = () => {
      const sid = sessionUUIDRef.current;
      if (!sid) {
        return;
      }
      intentionalCloseRef.current = true;
      const url = `/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(sid)}`;
      void fetch(url, { method: "DELETE", credentials: "include", keepalive: true }).catch(() => {});
    };
    window.addEventListener("pagehide", onUnload);
    return () => {
      window.removeEventListener("pagehide", onUnload);
      intentionalCloseRef.current = true;
      const sid = sessionUUIDRef.current;
      teardownVoiceRuntime();
      if (sid) {
        void fetch(`/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(sid)}`, {
          method: "DELETE",
          credentials: "include",
          keepalive: true,
        }).catch(() => {});
      }
    };
  }, []);

  useEffect(() => {
    if (!sessionUUID) {
      return undefined;
    }
    let cancelled = false;
    const poll = async () => {
      try {
        const response = await fetch(
          `/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(sessionUUID)}`,
          { credentials: "include" },
        );
        if (cancelled) {
          return;
        }
        if (response.status === 404) {
          setLastError("Voice session no longer exists");
          setConnectionState("error");
          return;
        }
        if (!response.ok) {
          return;
        }
        const payload = (await response.json()) as VoiceSessionStatus;
        if (cancelled) {
          return;
        }
        if (payload.state) {
          applySessionState(payload.state);
        }
        if (payload.last_error) {
          setLastError(payload.last_error);
          setStatusMessage(payload.last_error);
        }
      } catch {
        // Polling is best-effort; the websocket is the live channel.
      }
    };
    void poll();
    const interval = window.setInterval(() => {
      void poll();
    }, 1500);
    return () => {
      cancelled = true;
      window.clearInterval(interval);
    };
  }, [chatUUID, sessionUUID]);

  const startVoice = async () => {
    setIsBusy(true);
    setStatusMessage("");
    setLastError("");
    setPartialTranscript("");
    setCommittedTranscript("");
    setAudioChunksPlayed(0);
    intentionalCloseRef.current = false;
    interruptedRef.current = false;
    interruptPendingRef.current = false;
    sessionStateRef.current = "idle";
    setSessionState("idle");
    teardownVoiceRuntime();
    let nextSessionUUID = "";
    try {
      const response = await fetch(`/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions`, {
        method: "POST",
        credentials: "include",
      });
      if (!response.ok) {
        throw new Error((await response.text()) || "Failed to create voice session");
      }
      const payload = (await response.json()) as VoiceSessionResponse;
      nextSessionUUID = payload.session_uuid || "";
      if (!nextSessionUUID) {
        throw new Error("Voice session UUID missing");
      }
      setSessionUUID(nextSessionUUID);
      sessionUUIDRef.current = nextSessionUUID;
      updateSessionState(payload.state || "created", { force: true });
      setConnectionState("connecting");
      setStatusMessage("Connecting voice session...");

      const ws = await openVoiceSocket(nextSessionUUID);
      await startCapture(ws);
      setStatusMessage("Voice session connected. Speak to start.");
    } catch (error) {
      const message = error instanceof Error ? error.message : "Unable to start voice mode";
      setLastError(message);
      setStatusMessage(message);
      setConnectionState("error");
      teardownVoiceRuntime();
      if (nextSessionUUID) {
        try {
          await fetch(
            `/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(nextSessionUUID)}`,
            { method: "DELETE", credentials: "include" },
          );
        } catch {
          // Best-effort cleanup.
        }
        setSessionUUID("");
        sessionUUIDRef.current = "";
      }
    } finally {
      setIsBusy(false);
    }
  };

  const interruptVoice = async () => {
    const sid = sessionUUIDRef.current || sessionUUID;
    if (!sid || interruptPendingRef.current || isBusy) {
      return;
    }
    if (
      interruptedRef.current ||
      sessionStateRef.current === "interrupted" ||
      sessionStateRef.current === "closed" ||
      sessionStateRef.current === "error"
    ) {
      return;
    }
    interruptPendingRef.current = true;
    interruptedRef.current = true;
    updateSessionState("interrupted", { force: true });
    setIsBusy(true);
    // Stop local capture/playback immediately: no more PCM frames are sent,
    // and the UI must not keep showing a live input meter while interrupted.
    stopCapture();
    stopPlayback();
    setLevel(0);
    setLocalLevel(0);
    setStatusMessage("Voice session interrupted.");
    try {
      const response = await fetch(
        `/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(sid)}/interrupt`,
        { method: "POST", credentials: "include" },
      );
      if (!response.ok) {
        throw new Error((await response.text()) || "Failed to interrupt voice session");
      }
    } catch (error) {
      setLastError(error instanceof Error ? error.message : "Unable to interrupt voice mode");
    } finally {
      interruptPendingRef.current = false;
      setIsBusy(false);
    }
  };

  const endVoice = async () => {
    const sid = sessionUUID || sessionUUIDRef.current;
    intentionalCloseRef.current = true;
    interruptPendingRef.current = false;
    interruptedRef.current = true;
    setIsBusy(true);
    stopCapture();
    stopPlayback();
    setLevel(0);
    setLocalLevel(0);
    try {
      if (!sid) {
        teardownVoiceRuntime();
        updateSessionState("closed", { force: true });
        setConnectionState("closed");
        return;
      }
      if (eventsSocketRef.current) {
        eventsSocketRef.current.onclose = null;
        eventsSocketRef.current.onerror = null;
        eventsSocketRef.current.onmessage = null;
        eventsSocketRef.current.close();
        eventsSocketRef.current = null;
      }
      const response = await fetch(
        `/api/v1/chats/${encodeURIComponent(chatUUID)}/voice/sessions/${encodeURIComponent(sid)}`,
        { method: "DELETE", credentials: "include" },
      );
      if (!response.ok && response.status !== 404) {
        throw new Error((await response.text()) || "Failed to close voice session");
      }
      teardownVoiceRuntime();
      updateSessionState("closed", { force: true });
      setConnectionState("closed");
      setStatusMessage("Voice mode stopped.");
      setSessionUUID("");
      sessionUUIDRef.current = "";
    } catch (error) {
      setLastError(error instanceof Error ? error.message : "Unable to stop voice mode");
      setStatusMessage(error instanceof Error ? error.message : "Unable to stop voice mode");
      teardownVoiceRuntime();
    } finally {
      setIsBusy(false);
    }
  };

  const connectionLabel =
    connectionState === "connected"
      ? "Connected"
      : connectionState === "connecting"
        ? "Connecting"
        : connectionState === "error"
          ? "Connection error"
          : connectionState === "closed"
            ? "Closed"
            : "Idle";
  const live = wsConnected;
  const activeVoiceState = sessionUUID && ["listening", "transcribing", "thinking", "speaking"].includes(sessionState);

  return (
    <div
      data-testid="voice-composer"
      data-session-uuid={sessionUUID}
      data-session-state={sessionState}
      data-connection-state={connectionState}
      data-audio-chunks={audioChunksPlayed}
      className="border-t border-border/70 bg-background/95 px-4 pb-4 pt-3 backdrop-blur-sm"
    >
      <div className="mx-auto flex w-full max-w-3xl flex-col gap-3">
        <div className="flex flex-wrap items-center gap-2">
          <Badge variant="outline">Mode: voice</Badge>
          <Badge
            data-testid="voice-connection-badge"
            variant={live ? "secondary" : "outline"}
            className={connectionState === "error" ? "border-destructive/60 text-destructive" : undefined}
          >
            {connectionLabel}
          </Badge>
          <Badge data-testid="voice-session-state" variant="outline">
            {voiceStatusLabel(normaliseVoiceSessionState(sessionState))}
          </Badge>
          {sessionUUID ? <Badge variant="outline">Session {sessionUUID.slice(0, 8)}</Badge> : null}
          {live ? (
            <span className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
              <span
                className={`inline-block size-2 rounded-full ${activeVoiceState ? "animate-pulse bg-primary" : "bg-muted-foreground/50"}`}
              />
              {activeVoiceState ? "Voice session live" : "Voice connected"}
            </span>
          ) : null}
        </div>
        {partialTranscript ? (
          <div data-testid="voice-partial-transcript" className="rounded-lg border border-border/70 bg-muted/40 px-3 py-2 text-sm">
            <span className="font-medium">Annotating:</span> {partialTranscript}
          </div>
        ) : null}
        {committedTranscript ? (
          <div data-testid="voice-committed-transcript" className="rounded-lg border border-border/70 bg-card px-3 py-2 text-sm">
            <span className="font-medium">Last committed:</span> {committedTranscript}
          </div>
        ) : null}
        <VoiceLevelIndicator level={level} connected={wsConnected} />
        {localLevel > 0 && !wsConnected ? (
          <p className="text-xs text-muted-foreground">Microphone signal detected (waiting for backend).</p>
        ) : null}
        <div className="flex flex-wrap gap-2">
          {!sessionUUID ? (
            <Button type="button" data-testid="voice-start" onClick={startVoice} disabled={isBusy}>
              Start voice
            </Button>
          ) : (
            <>
              <Button
                type="button"
                variant="outline"
                data-testid="voice-interrupt"
                onClick={interruptVoice}
                disabled={
                  isBusy ||
                  !wsConnected ||
                  sessionState === "interrupted" ||
                  sessionState === "closed" ||
                  sessionState === "error"
                }
              >
                Interrupt
              </Button>
              <Button type="button" variant="outline" data-testid="voice-end" onClick={endVoice} disabled={isBusy}>
                End voice
              </Button>
            </>
          )}
          <Button type="button" variant="ghost" onClick={() => navigate(`/chat/${encodeURIComponent(chatUUID)}`)}>
            Back to text chat
          </Button>
        </div>
        {statusMessage ? (
          <p data-testid="voice-status-message" className="text-xs text-muted-foreground">
            {statusMessage}
          </p>
        ) : null}
        {lastError ? (
          <p data-testid="voice-error" className="text-xs text-destructive">
            {lastError}
          </p>
        ) : null}
        {audioChunksPlayed > 0 ? (
          <p data-testid="voice-audio-status" className="text-xs text-muted-foreground">
            Assistant audio responses: {audioChunksPlayed}
          </p>
        ) : null}
      </div>
    </div>
  );
}

export function VoiceChatPage({ chatUUID }: { chatUUID: string }) {
  const { data: chat } = useSWR<ChatSummary>(chatUUID ? `/api/v1/chats/${encodeURIComponent(chatUUID)}` : null, fetcher);
  const isAutomated = Boolean(chat?.partner?.is_automated || chat?.partner?.is_bot);

  return (
    <>
      <ChatBase chatUUID={chatUUID} navigateTo={(to: string) => navigate(to)}>
        {isAutomated ? (
          <MessagesView chatUUID={chatUUID} hideInput footerSlot={<VoiceComposer chatUUID={chatUUID} />} />
        ) : (
          <div className="mx-auto mt-10 w-full max-w-xl px-4">
            <Card>
              <CardHeader>
                <CardTitle>Voice mode unavailable</CardTitle>
                <CardDescription>
                  Voice mode currently supports automated chats only.
                </CardDescription>
              </CardHeader>
              <CardContent>
                <Button type="button" onClick={() => navigate(`/chat/${encodeURIComponent(chatUUID)}`)}>
                  Back to chat
                </Button>
              </CardContent>
            </Card>
          </div>
        )}
      </ChatBase>
      <WebsocketHandler />
    </>
  );
}
