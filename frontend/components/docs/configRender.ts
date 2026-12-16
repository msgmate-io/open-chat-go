/**
 * Deterministic YAML rendering for the documentation's switchable config
 * blocks. JSON is rendered with `JSON.stringify`; both views come from the same
 * JavaScript object, so they cannot drift apart.
 */
const RESERVED = new Set(["true", "false", "null", "~", "yes", "no", "on", "off"])

export const isPlainScalar = (value: string): boolean => {
  if (value === "") return false
  if (value !== value.trim()) return false
  if (RESERVED.has(value.toLowerCase())) return false
  if (/^[-?:,[\]{}#&*!|>'"%@`]/.test(value)) return false
  if (/[:#]\s/.test(value)) return false
  if (value.endsWith(":")) return false
  if (/[\n\r\t]/.test(value)) return false
  return true
}

export const quoteYaml = (value: string): string =>
  `"${value.replace(/\\/g, "\\\\").replace(/"/g, '\\"').replace(/\n/g, "\\n")}"`

export const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null && !Array.isArray(value)

const scalar = (value: unknown): string => {
  if (value === null || value === undefined) return "null"
  if (typeof value === "number" || typeof value === "boolean") return String(value)
  const text = String(value)
  return isPlainScalar(text) ? text : quoteYaml(text)
}

/**
 * Minimal YAML renderer covering the shapes an open-chat document uses
 * (mappings, sequences, scalars and block strings); it is not a general YAML
 * implementation.
 */
export const toYaml = (value: unknown, indent = 0): string => {
  const pad = " ".repeat(indent)
  if (Array.isArray(value)) {
    if (value.length === 0) return "[]"
    return value
      .map((item) => {
        if (isRecord(item)) {
          const body = toYaml(item, indent + 2)
          return `${pad}- ${body.trimStart()}`
        }
        if (Array.isArray(item)) return `${pad}- ${toYaml(item, indent + 2).trimStart()}`
        return `${pad}- ${scalar(item)}`
      })
      .join("\n")
  }
  if (isRecord(value)) {
    const entries = Object.entries(value).filter(([, item]) => item !== undefined)
    if (entries.length === 0) return "{}"
    return entries
      .map(([key, item]) => {
        const renderedKey = isPlainScalar(key) ? key : quoteYaml(key)
        if (isRecord(item)) {
          if (Object.keys(item).length === 0) return `${pad}${renderedKey}: {}`
          return `${pad}${renderedKey}:\n${toYaml(item, indent + 2)}`
        }
        if (Array.isArray(item)) {
          if (item.length === 0) return `${pad}${renderedKey}: []`
          return `${pad}${renderedKey}:\n${toYaml(item, indent + 2)}`
        }
        if (typeof item === "string" && item.includes("\n")) {
          const lines = item
            .split("\n")
            .map((line) => `${pad}  ${line}`)
            .join("\n")
          return `${pad}${renderedKey}: |\n${lines}`
        }
        return `${pad}${renderedKey}: ${scalar(item)}`
      })
      .join("\n")
  }
  return `${pad}${scalar(value)}`
}
