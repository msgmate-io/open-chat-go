import React from "react";
import { Button } from "../../../components/button";
import {
  chatDiagnostics,
  createRateCounter,
  isDiagnosticsModeEnabled,
  type ChatDiagnosticsErrorReport,
} from "./chat-diagnostics";

export type ChatViewErrorBoundaryProps = {
  /** Route shown in the report and used for the "Back to chats" link. */
  route?: string;
  chatUUID?: string;
  children: React.ReactNode;
  /** Optional recovery hook, e.g. revalidate the transcript query. */
  onRecover?: () => void;
  /** Diagnostics instance (injectable for tests). */
  diagnostics?: typeof chatDiagnostics;
};

type ChatViewErrorBoundaryState = {
  error: Error | null;
  report: ChatDiagnosticsErrorReport | null;
  attempts: number;
};

/**
 * ci#1280: route-level error boundary for the chat tree.
 *
 * A thrown render inside `MessagesView` (bad markdown, unexpected payload
 * shape, a hook crash) used to unmount the whole tab. This keeps the shell
 * alive and offers a recoverable panel: reload the transcript (remount the
 * tree) or go back to the chat list. The error report - route + the last 50
 * breadcrumbs - is handed to `chatDiagnostics`, so it ends up in
 * `window.__openchat_diag` and in the crash marker of the next load.
 */
export class ChatViewErrorBoundary extends React.Component<
  ChatViewErrorBoundaryProps,
  ChatViewErrorBoundaryState
> {
  state: ChatViewErrorBoundaryState = { error: null, report: null, attempts: 0 };

  static getDerivedStateFromError(error: Error): Partial<ChatViewErrorBoundaryState> {
    return { error };
  }

  componentDidCatch(error: Error, info: React.ErrorInfo) {
    const diagnostics = this.props.diagnostics ?? chatDiagnostics;
    const report = diagnostics.reportError(error, {
      route: this.props.route,
      componentStack: info?.componentStack ?? undefined,
    });
    this.setState((prev) => ({ report, attempts: prev.attempts + 1 }));
    // Never swallow the error silently: keep it in the devtools console too.
    console.error("[openchat] chat view crashed", report);
  }

  private handleRecover = () => {
    try {
      this.props.onRecover?.();
    } catch (recoverError) {
      console.error("[openchat] chat recovery hook failed", recoverError);
    }
    (this.props.diagnostics ?? chatDiagnostics).record("error:recover", { persist: true });
    this.setState({ error: null, report: null });
  };

  private handleReload = () => {
    if (typeof window !== "undefined") {
      window.location.reload();
    }
  };

  render() {
    const { error, report } = this.state;
    if (!error) return this.props.children;

    const breadcrumbs = report?.breadcrumbs ?? [];
    return (
      <div
        className="flex h-full w-full flex-col items-center justify-center gap-4 p-6 text-center"
        data-testid="chat-error-panel"
        role="alert"
      >
        <div className="max-w-md space-y-2">
          <h2 className="text-lg font-semibold">This chat view crashed</h2>
          <p className="text-sm text-muted-foreground">
            The transcript could not be rendered. Nothing was lost - the
            conversation is stored server-side. Reload the transcript or go back
            to your chats.
          </p>
          <p className="text-xs text-muted-foreground break-words" data-testid="chat-error-message">
            {error.message || error.name || "Unknown render error"}
          </p>
          {this.props.route ? (
            <p className="text-xs text-muted-foreground" data-testid="chat-error-route">
              route: {this.props.route}
            </p>
          ) : null}
        </div>
        <div className="flex flex-wrap items-center justify-center gap-2">
          <Button onClick={this.handleRecover} data-testid="chat-error-recover">
            Reload transcript
          </Button>
          <Button variant="secondary" onClick={this.handleReload} data-testid="chat-error-reload">
            Reload page
          </Button>
          <a
            href="/chat"
            className="rounded-md border px-3 py-2 text-sm hover:bg-accent"
            data-testid="chat-error-back"
          >
            Back to chats
          </a>
        </div>
        {breadcrumbs.length > 0 ? (
          <details className="w-full max-w-lg text-left">
            <summary className="cursor-pointer text-xs text-muted-foreground">
              Last {breadcrumbs.length} events
            </summary>
            <pre
              className="mt-2 max-h-56 overflow-auto rounded-md bg-muted p-2 text-[11px] leading-tight"
              data-testid="chat-error-breadcrumbs"
            >
              {breadcrumbs.join("\n")}
            </pre>
          </details>
        ) : null}
      </div>
    );
  }
}

/**
 * ci#1280: `?diag=1` overlay - heap size, delta rate, render count and dropped
 * frames. Deliberately tiny and DOM-cheap; it only mounts in diagnostics mode.
 */
export function ChatDiagnosticsOverlay({ chatUUID }: { chatUUID?: string }) {
  const [enabled] = React.useState(() =>
    isDiagnosticsModeEnabled(
      typeof window !== "undefined" ? window.location?.search : undefined,
    ),
  );
  const [stats, setStats] = React.useState({
    heapMB: 0,
    deltaRate: 0,
    renders: 0,
    droppedFrames: 0,
    hidden: false,
    pending: 0,
  });
  const countersRef = React.useRef({ deltas: createRateCounter(1000), dropped: 0, renders: 0 });

  React.useEffect(() => {
    if (!enabled || typeof window === "undefined") return;
    countersRef.current.renders += 1;

    let raf = 0;
    let lastFrame = performance.now();
    const tick = (time: number) => {
      const delta = time - lastFrame;
      lastFrame = time;
      // A frame budget of 32ms tolerates 30fps devices while still counting
      // genuinely janky frames.
      if (delta > 32) countersRef.current.dropped += 1;
      raf = requestAnimationFrame(tick);
    };
    raf = requestAnimationFrame(tick);

    const interval = window.setInterval(() => {
      const perf = performance as Performance & { memory?: { usedJSHeapSize: number } };
      const heap = perf.memory?.usedJSHeapSize;
      setStats({
        heapMB: heap ? Math.round((heap / (1024 * 1024)) * 10) / 10 : 0,
        deltaRate: countersRef.current.deltas.rate(),
        renders: countersRef.current.renders,
        droppedFrames: countersRef.current.dropped,
        hidden: typeof document !== "undefined" ? document.hidden === true : false,
        pending: 0,
      });
    }, 1000);

    return () => {
      cancelAnimationFrame(raf);
      window.clearInterval(interval);
    };
  }, [enabled]);

  if (!enabled) return null;

  return (
    <div
      className="pointer-events-none fixed bottom-2 left-2 z-50 rounded-md bg-black/75 px-2 py-1 font-mono text-[10px] leading-tight text-white"
      data-testid="chat-diagnostics-overlay"
    >
      <div>chat {chatUUID ? chatUUID.slice(0, 8) : "?"}</div>
      <div>heap {stats.heapMB ? `${stats.heapMB}MB` : "n/a"}</div>
      <div>delta {stats.deltaRate}/s</div>
      <div>renders {stats.renders}</div>
      <div>dropped {stats.droppedFrames}</div>
      <div>tab {stats.hidden ? "hidden" : "visible"}</div>
    </div>
  );
}
