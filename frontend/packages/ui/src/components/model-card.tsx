import { Badge } from "./badge"
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from "./card"
import { cn } from "../lib/utils"

export type ModelCardData = {
  title: string
  modelId: string
  description?: string
  backend?: string
  maxTokens?: number
  context?: number
  isDefault?: boolean
  bots?: string[]
}

export function ModelCard({
  model,
  selectable = false,
  selected = false,
  onSelectChange,
  actions,
  className,
}: {
  model: ModelCardData
  selectable?: boolean
  selected?: boolean
  onSelectChange?: (selected: boolean) => void
  actions?: React.ReactNode
  className?: string
}) {
  return (
    <Card
      className={cn(
        "relative flex h-full min-w-0 touch-pan-y flex-col border border-border bg-card transition-[border-color,box-shadow,background-color]",
        selected && "border-primary/70 bg-primary/5 shadow-md ring-1 ring-primary/30",
        className,
      )}
    >
      {selectable ? (
        <label className="absolute right-3 top-3 z-10 flex cursor-pointer items-center gap-1 rounded-md bg-background/90 px-1.5 py-1 text-xs">
          <input
            type="checkbox"
            checked={selected}
            onChange={(event) => onSelectChange?.(event.target.checked)}
          />
          Select
        </label>
      ) : null}
      <CardHeader className="pb-2">
        <div className="flex min-w-0 items-start justify-between gap-2">
          <CardTitle className="line-clamp-2 min-w-0 break-words text-base">{model.title || model.modelId}</CardTitle>
        </div>
        <CardDescription className="break-all font-mono text-xs text-muted-foreground">
          {model.modelId}
        </CardDescription>
      </CardHeader>
      <CardContent className="flex min-w-0 flex-1 flex-col gap-3">
        <p className="line-clamp-3 min-w-0 break-words text-sm text-muted-foreground">
          {model.description || "No description available."}
        </p>
        <div className="flex flex-wrap gap-1.5">
          {model.backend ? <Badge variant="outline">{model.backend}</Badge> : null}
          {typeof model.maxTokens === "number" ? (
            <Badge variant="outline">max {model.maxTokens}</Badge>
          ) : null}
          {typeof model.context === "number" ? <Badge variant="outline">ctx {model.context}</Badge> : null}
          {model.isDefault ? <Badge variant="secondary">default</Badge> : null}
        </div>
        <dl className="mt-auto grid gap-1 border-t border-border pt-2 text-[0.7rem] text-muted-foreground">
          <div className="flex min-w-0 items-baseline justify-between gap-2">
            <dt>origin</dt>
            <dd className="min-w-0 truncate text-right">{model.backend || "unknown"}</dd>
          </div>
          <div className="flex min-w-0 items-baseline justify-between gap-2">
            <dt>context</dt>
            <dd className="min-w-0 truncate text-right">
              {typeof model.context === "number" ? model.context : "—"}
              {typeof model.maxTokens === "number" ? ` / max ${model.maxTokens}` : ""}
            </dd>
          </div>
          <div className="flex min-w-0 items-baseline justify-between gap-2">
            <dt>bots</dt>
            <dd className="min-w-0 truncate text-right">
              {(model.bots?.length ?? 0) > 0 ? model.bots?.join(", ") : "none"}
            </dd>
          </div>
        </dl>
        {actions ? <div className="pt-1">{actions}</div> : null}
      </CardContent>
    </Card>
  )
}
