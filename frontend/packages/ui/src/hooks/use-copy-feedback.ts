import * as React from "react"

/**
 * Copy text to the clipboard and expose a short-lived "copied" flag for a
 * toast/`aria-live` confirmation.
 *
 * Falls back to a hidden textarea and `document.execCommand("copy")` because
 * `navigator.clipboard` is unavailable on insecure origins and in some
 * embedded webviews; the docs pages are also served over plain HTTP during
 * local development.
 */
export function useCopyFeedback(resetMs = 1800) {
  const [copied, setCopied] = React.useState(false)
  const timer = React.useRef<ReturnType<typeof setTimeout> | null>(null)

  React.useEffect(() => {
    return () => {
      if (timer.current) clearTimeout(timer.current)
    }
  }, [])

  const copy = React.useCallback(
    async (value: string) => {
      let ok = false
      try {
        if (typeof navigator !== "undefined" && navigator.clipboard?.writeText) {
          await navigator.clipboard.writeText(value)
          ok = true
        }
      } catch {
        ok = false
      }

      if (!ok && typeof document !== "undefined") {
        try {
          const textarea = document.createElement("textarea")
          textarea.value = value
          textarea.setAttribute("readonly", "")
          textarea.style.position = "fixed"
          textarea.style.top = "-1000px"
          textarea.style.opacity = "0"
          document.body.appendChild(textarea)
          textarea.select()
          ok = document.execCommand("copy")
          document.body.removeChild(textarea)
        } catch {
          ok = false
        }
      }

      if (ok) {
        setCopied(true)
        if (timer.current) clearTimeout(timer.current)
        timer.current = setTimeout(() => setCopied(false), resetMs)
      }
      return ok
    },
    [resetMs],
  )

  return { copied, copy }
}
