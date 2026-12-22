import { useEffect, useRef, useState } from "react";
import { cn } from "../../lib/utils";

// How long one typewriter tick takes for a label of `length` characters. The
// whole reveal stays within roughly ~800ms regardless of label length, with a
// floor/ceiling so very short and very long labels both read naturally.
export function typewriterStepMs(length: number): number {
  const safeLength = Math.max(1, length);
  return Math.max(16, Math.min(55, Math.floor(800 / safeLength)));
}

// Whether a title change should be revealed character by character. The first
// render (or an unchanged title) is not animated; a label that appears or is
// replaced while the row is mounted is. `prefers-reduced-motion` disables the
// animation entirely.
export function shouldAnimateTypewriterChange(
  previous: string,
  next: string,
  reduceMotion: boolean,
): boolean {
  if (reduceMotion) {
    return false;
  }
  return next.length > 0 && previous !== next;
}

export function prefersReducedMotion(): boolean {
  return (
    typeof window !== "undefined" &&
    typeof window.matchMedia === "function" &&
    window.matchMedia("(prefers-reduced-motion: reduce)").matches
  );
}

// TypewriterLabel reveals a changed chat label (for example one written by the
// internal-automations chat-labeling bot) character by character. SSR and the
// first client render show the full label so there is no hydration flash; only
// a subsequent title change is animated. Screen readers always get the full
// text through aria-label.
export function TypewriterLabel({
  text,
  className,
}: {
  text: string;
  className?: string;
}) {
  const value = text ?? "";
  const [shown, setShown] = useState(value);
  const previousRef = useRef(value);

  useEffect(() => {
    const previous = previousRef.current;
    previousRef.current = value;
    if (previous === value) {
      return;
    }
    if (!shouldAnimateTypewriterChange(previous, value, prefersReducedMotion())) {
      setShown(value);
      return;
    }
    setShown("");
    let index = 0;
    const timer = window.setInterval(() => {
      index += 1;
      setShown(value.slice(0, index));
      if (index >= value.length) {
        window.clearInterval(timer);
      }
    }, typewriterStepMs(value.length));
    return () => window.clearInterval(timer);
  }, [value]);

  if (!value) {
    return null;
  }

  const animating = shown.length < value.length;
  return (
    <span
      className={cn("inline", className)}
      aria-label={value}
      data-typewriter-label={animating ? "active" : "idle"}
    >
      <span aria-hidden="true">{shown}</span>
      {animating ? (
        <span aria-hidden="true" className="ml-px inline-block animate-pulse">
          ▌
        </span>
      ) : null}
    </span>
  );
}
