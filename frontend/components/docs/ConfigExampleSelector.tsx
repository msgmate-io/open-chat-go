"use client"

import { useCallback, useEffect, useState } from "react"
import { cn } from "@open-chat-go/ui"
import { ConfigExample } from "./ConfigExample"
import { configExampleList, configExamples } from "./configExamples"

const readExampleFromHash = (): string | null => {
  if (typeof window === "undefined") {
    return null
  }
  const hash = window.location.hash.replace(/^#/, "")
  const queryIndex = hash.indexOf("?")
  if (queryIndex === -1) {
    return null
  }
  const params = new URLSearchParams(hash.slice(queryIndex + 1))
  return params.get("example")
}

/**
 * One example at a time: a selector listing every example name, followed by
 * the selected document rendered by `<ConfigExample />` (with its own
 * YAML/JSON toggle). The examples page therefore never dumps a wall of YAML on
 * the reader, and each view is a complete document rather than a fragment.
 */
export function ConfigExampleSelector({ className }: { className?: string }) {
  const [selectedId, setSelectedId] = useState<string>(
    () => readExampleFromHash() ?? configExampleList[0]?.id ?? "",
  )

  useEffect(() => {
    const syncFromHash = () => {
      const requested = readExampleFromHash()
      if (requested && configExamples[requested]) {
        setSelectedId(requested)
      }
    }
    window.addEventListener("hashchange", syncFromHash)
    return () => window.removeEventListener("hashchange", syncFromHash)
  }, [])

  const select = useCallback((id: string) => {
    setSelectedId(id)
    if (typeof window !== "undefined") {
      const nextHash = `#open-chat-config-examples?example=${encodeURIComponent(id)}`
      window.history.replaceState(null, "", nextHash)
    }
  }, [])

  const selected = configExamples[selectedId] ?? configExampleList[0]

  return (
    <section className={cn("config-example-selector", className)}>
      <div className="config-example-selector__label" id="config-example-selector-label">
        Choose an example
      </div>
      <div
        className="config-example-selector__options"
        role="group"
        aria-labelledby="config-example-selector-label"
      >
        {configExampleList.map((example) => (
          <button
            key={example.id}
            type="button"
            onClick={() => select(example.id)}
            aria-pressed={selected?.id === example.id}
            className={cn(
              "config-example-selector__option",
              selected?.id === example.id && "config-example-selector__option--active",
            )}
          >
            {example.title}
          </button>
        ))}
      </div>
      {selected ? <ConfigExample key={selected.id} id={selected.id} /> : null}
    </section>
  )
}

export default ConfigExampleSelector
