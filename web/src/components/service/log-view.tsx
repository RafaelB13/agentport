import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { splitStamp } from '@/lib/logs.js'
import { cn } from '@/lib/utils'

// ROW is the height of one unwrapped line, in pixels (text-xs leading-5).
const ROW = 20
// OVERSCAN is how many lines are drawn above and below the visible ones.
const OVERSCAN = 30

// LogLine shows a line with its timestamp dimmed.
function LogLine({ line, wrap }: { line: string; wrap: boolean }) {
  const [stamp, rest] = splitStamp(line)
  return (
    <div className={cn('px-3 leading-5', wrap ? 'whitespace-pre-wrap break-all' : 'h-5 whitespace-pre')}>
      {stamp && <span className="select-text text-muted-foreground/70">{stamp} </span>}
      {rest || ' '}
    </div>
  )
}

// LogView is a scrolling, monospace log. Unwrapped lines have a fixed height,
// so only the visible ones are drawn; wrapped lines are drawn all (the buffer
// is capped). It stays at the bottom while the reader is there, and holds its
// place when they scroll up.
export function LogView({ lines, wrap, label }: { lines: string[]; wrap: boolean; label: string }) {
  const ref = useRef<HTMLDivElement>(null)
  const atBottom = useRef(true)
  const [scrollTop, setScrollTop] = useState(0)
  const [height, setHeight] = useState(480)

  useEffect(() => {
    const element = ref.current
    if (!element) return
    const observer = new ResizeObserver(() => setHeight(element.clientHeight))
    observer.observe(element)
    setHeight(element.clientHeight)
    return () => observer.disconnect()
  }, [])

  useLayoutEffect(() => {
    const element = ref.current
    if (element && atBottom.current) {
      element.scrollTop = element.scrollHeight
      setScrollTop(element.scrollTop)
    }
  }, [lines, wrap])

  function onScroll() {
    const element = ref.current
    if (!element) return
    atBottom.current = element.scrollHeight - element.scrollTop - element.clientHeight < ROW * 2
    setScrollTop(element.scrollTop)
  }

  let body
  if (wrap) {
    body = lines.map((line, index) => <LogLine key={index} line={line} wrap />)
  } else {
    const first = Math.max(0, Math.floor(scrollTop / ROW) - OVERSCAN)
    const last = Math.min(lines.length, Math.ceil((scrollTop + height) / ROW) + OVERSCAN)
    // The padding stands for the lines above; the height for all of them.
    body = (
      <div className="w-max min-w-full" style={{ height: lines.length * ROW, paddingTop: first * ROW }}>
        {lines.slice(first, last).map((line, index) => (
          <LogLine key={first + index} line={line} wrap={false} />
        ))}
      </div>
    )
  }

  return (
    <div
      ref={ref}
      role="log"
      aria-label={label}
      aria-live="off"
      tabIndex={0}
      onScroll={onScroll}
      className="min-h-0 flex-1 overflow-auto bg-muted/40 py-2 font-mono text-xs font-normal text-foreground focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-inset focus-visible:ring-ring"
    >
      {body}
    </div>
  )
}
