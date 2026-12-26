import { useEffect, useRef, useState } from "react"
import { Download, FileCode2, FileJson, FileText, Loader2 } from "lucide-react"
import { Button } from "../button"
import { Dialog, DialogContent, DialogTitle } from "../dialog"
import { Input } from "../input"
import { Text, TextTypes } from "../text"
import {
  EXPORT_COUNT_PRESETS,
  DEFAULT_EXPORT_COUNT_VALUE,
  buildExportJson,
  buildPrintDocument,
  exportFilename,
  fetchMessagesForExport,
  messagesToMarkdown,
  parseExportCount,
  type ExportCountSelection,
  type ExportFormat,
} from "./export-chat"

const FORMAT_CARDS: {
  value: ExportFormat
  label: string
  description: string
  TestId: string
}[] = [
  {
    value: "markdown",
    label: "Markdown (.md)",
    description: "Readable transcript with rendered formulas and fenced code",
    TestId: "export-format-markdown",
  },
  {
    value: "pdf",
    label: "PDF (.pdf)",
    description: "Print-ready document with rendered math and highlighted code",
    TestId: "export-format-pdf",
  },
  {
    value: "json",
    label: "JSON (.json)",
    description: "Raw API message objects, exactly as the backend returns them",
    TestId: "export-format-json",
  },
]

function triggerDownload(blob: Blob, filename: string) {
  const url = URL.createObjectURL(blob)
  const anchor = document.createElement("a")
  anchor.href = url
  anchor.download = filename
  anchor.rel = "noopener"
  document.body.appendChild(anchor)
  anchor.click()
  anchor.remove()
  // Give the browser a moment to start the download before revoking.
  window.setTimeout(() => URL.revokeObjectURL(url), 10_000)
}

/**
 * Renders the print document inside a hidden iframe and triggers the browser
 * print dialog from there, so math (KaTeX) and code highlighting are laid out
 * by the real browser engine. The document self-prints on load.
 */
function printHtmlDocument(html: string) {
  const existing = document.getElementById("chat-export-print-frame")
  if (existing) {
    existing.remove()
  }
  const frame = document.createElement("iframe")
  frame.id = "chat-export-print-frame"
  frame.setAttribute("aria-hidden", "true")
  frame.style.position = "fixed"
  frame.style.right = "0"
  frame.style.bottom = "0"
  frame.style.width = "0"
  frame.style.height = "0"
  frame.style.border = "0"
  frame.style.visibility = "hidden"
  document.body.appendChild(frame)

  const frameDocument = frame.contentDocument
  if (!frameDocument) {
    frame.remove()
    throw new Error("Could not prepare the print document")
  }
  frameDocument.open()
  frameDocument.write(html)
  frameDocument.close()

  // Fallback: if the document's own load handler could not print (for example
  // because the CDN assets were blocked), print it directly.
  window.setTimeout(() => {
    try {
      frame.contentWindow?.focus()
      frame.contentWindow?.print()
    } catch {
      /* the print dialog is best effort */
    }
  }, 2_500)
}

export function ExportChatModal({
  chat,
  open,
  setOpen,
}: {
  chat: any
  open: boolean
  setOpen: (open: boolean) => void
}) {
  const [format, setFormat] = useState<ExportFormat>("markdown")
  const [countValue, setCountValue] = useState<string>(DEFAULT_EXPORT_COUNT_VALUE)
  const [customCount, setCustomCount] = useState<string>("")
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [status, setStatus] = useState<string | null>(null)
  const mountedRef = useRef(true)

  useEffect(() => {
    mountedRef.current = true
    return () => {
      mountedRef.current = false
    }
  }, [])

  useEffect(() => {
    if (open) {
      setError(null)
      setStatus(null)
    }
  }, [open])

  const chatUUID: string | undefined = chat?.uuid
  const chatTitle: string = chat?.settings?.title || "Chat export"

  const selection: ExportCountSelection = parseExportCount(
    countValue === "custom" ? customCount : countValue,
  )

  const handleExport = async () => {
    if (!chatUUID || busy) {
      return
    }
    setBusy(true)
    setError(null)
    setStatus(null)
    try {
      const messages = await fetchMessagesForExport(chatUUID, selection)
      if (!mountedRef.current) {
        return
      }
      if (messages.length === 0) {
        setError("This chat has no messages to export.")
        return
      }
      const exportedAt = new Date()
      const filename = exportFilename(chatTitle, format, exportedAt)
      const options = { chatTitle, exportedAt, totalCount: messages.length }

      if (format === "markdown") {
        triggerDownload(
          new Blob([messagesToMarkdown(messages, options)], {
            type: "text/markdown;charset=utf-8",
          }),
          filename,
        )
        setStatus(`Exported ${messages.length} messages as Markdown.`)
      } else if (format === "json") {
        triggerDownload(
          new Blob([buildExportJson(messages, options)], {
            type: "application/json;charset=utf-8",
          }),
          filename,
        )
        setStatus(`Exported ${messages.length} messages as JSON.`)
      } else {
        printHtmlDocument(buildPrintDocument(messages, options))
        setStatus(
          `Opened ${messages.length} messages in the print dialog — choose "Save as PDF".`,
        )
      }
    } catch (exportError: any) {
      if (mountedRef.current) {
        setError(exportError?.message || "Export failed. Please try again.")
      }
    } finally {
      if (mountedRef.current) {
        setBusy(false)
      }
    }
  }

  return (
    <Dialog open={open} onOpenChange={setOpen}>
      <DialogContent
        data-testid="export-chat-modal"
        className="max-h-[85vh] w-[calc(100%-2rem)] max-w-md gap-0 overflow-y-auto p-4"
      >
        <DialogTitle className="flex items-center gap-2 text-sm font-semibold">
          <Download className="size-4" />
          Export chat
        </DialogTitle>

        <div className="mt-3 flex flex-col gap-3">
          <Text className="text-xs text-muted-foreground" type={TextTypes.Body6}>
            Choose a format and how many of the most recent messages to include.
          </Text>

          <div className="flex flex-col gap-2">
            <Text className="text-xs font-medium" type={TextTypes.Body6}>
              Format
            </Text>
            {FORMAT_CARDS.map((card) => (
              <button
                key={card.value}
                type="button"
                data-testid={card.TestId}
                aria-pressed={format === card.value}
                onClick={() => setFormat(card.value)}
                className={`flex items-start gap-2 rounded-md border p-2 text-left transition-colors ${
                  format === card.value
                    ? "border-primary bg-primary/5"
                    : "border-border/70 hover:bg-secondary"
                }`}
              >
                <span className="mt-0.5 shrink-0">
                  {card.value === "markdown" ? (
                    <FileText className="size-4" />
                  ) : card.value === "pdf" ? (
                    <FileCode2 className="size-4" />
                  ) : (
                    <FileJson className="size-4" />
                  )}
                </span>
                <span className="flex flex-col">
                  <span className="text-xs font-semibold">{card.label}</span>
                  <span className="text-[11px] text-muted-foreground">
                    {card.description}
                  </span>
                </span>
              </button>
            ))}
          </div>

          <div className="flex flex-col gap-2">
            <label
              className="text-xs font-medium"
              htmlFor="export-message-count"
            >
              Messages to export
            </label>
            <select
              id="export-message-count"
              data-testid="export-message-count"
              value={countValue}
              onChange={(event) => setCountValue(event.target.value)}
              className="h-8 w-full rounded-md border border-border bg-background px-2 text-xs"
            >
              {EXPORT_COUNT_PRESETS.map((preset) => (
                <option key={preset.value} value={preset.value}>
                  {preset.label}
                </option>
              ))}
              <option value="custom">Last N…</option>
            </select>
            {countValue === "custom" && (
              <Input
                data-testid="export-message-count-custom"
                type="number"
                min={1}
                value={customCount}
                placeholder="Number of most recent messages"
                onChange={(event) => setCustomCount(event.target.value)}
                className="h-8 text-xs"
              />
            )}
          </div>

          {error && (
            <Text
              className="text-xs text-destructive"
              type={TextTypes.Body6}
              data-testid="export-chat-error"
            >
              {error}
            </Text>
          )}
          {status && !error && (
            <Text
              className="text-xs text-muted-foreground"
              type={TextTypes.Body6}
              data-testid="export-chat-status"
            >
              {status}
            </Text>
          )}

          <div className="flex items-center justify-end gap-2">
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="h-8 px-3 text-xs"
              onClick={() => setOpen(false)}
              disabled={busy}
            >
              Close
            </Button>
            <Button
              type="button"
              size="sm"
              className="h-8 px-3 text-xs"
              data-testid="export-chat-submit"
              disabled={!chatUUID || busy}
              onClick={handleExport}
            >
              {busy ? (
                <Loader2 className="mr-1.5 size-3.5 animate-spin" />
              ) : (
                <Download className="mr-1.5 size-3.5" />
              )}
              Export
            </Button>
          </div>
        </div>
      </DialogContent>
    </Dialog>
  )
}

export default ExportChatModal
