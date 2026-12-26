import { useEffect, useRef, useState } from 'react'
import { Terminal } from '@xterm/xterm'
import '@xterm/xterm/css/xterm.css'
import { apiRequest, redactCommand } from '../api'

export function TerminalPage() {
  const containerRef = useRef<HTMLDivElement | null>(null)
  const [history, setHistory] = useState<string[]>([])

  useEffect(() => {
    if (!containerRef.current) return
    const term = new Terminal({
      fontFamily: '"JetBrains Mono", ui-monospace, monospace',
      fontSize: 12,
      cursorBlink: true,
      theme: {
        background: '#0C1013',
        foreground: '#E9EDF0',
        cursor: '#46E6B0',
        selectionBackground: '#24303A',
      },
      rows: 20,
    })
    term.open(containerRef.current)
    term.writeln('\x1b[32mCACHEX Control Room Terminal\x1b[0m (AUTH credentials are automatically redacted)')
    const prompt = () => term.write('\r\n\x1b[32mcachex>\x1b[0m ')
    prompt()

    let line = ''
    const disp = term.onData((data) => {
      if (data === '\r') {
        const raw = line.trim()
        line = ''
        term.write('\r\n')
        if (!raw) {
          prompt()
          return
        }
        setHistory((h) => [redactCommand(raw), ...h].slice(0, 20))
        const parts = raw.match(/(?:[^\s"]+|"[^"]*")+/g)?.map((p) => p.replace(/^"|"$/g, '')) ?? []
        const [command, ...args] = parts
        void apiRequest<{ result: unknown }>('/api/v1/commands', {
          method: 'POST',
          body: JSON.stringify({ command, args }),
        })
          .then((res) => {
            term.writeln(typeof res.result === 'string' ? res.result : JSON.stringify(res.result))
          })
          .catch((err) => {
            term.writeln(`\x1b[31m(error) ${err instanceof Error ? err.message : 'failed'}\x1b[0m`)
          })
          .finally(() => prompt())
      } else if (data === '\x7f') {
        if (line.length > 0) {
          line = line.slice(0, -1)
          term.write('\b \b')
        }
      } else if (data >= ' ') {
        line += data
        term.write(data)
      }
    })

    return () => {
      disp.dispose()
      term.dispose()
    }
  }, [])

  return (
    <div className="grid grid-cols-1 lg:grid-cols-4 gap-3">
      <div className="lg:col-span-3 bg-[#0C1013] border border-[#24303A] rounded-[4px] p-2">
        <div ref={containerRef} />
      </div>
      <div className="bg-[#151C22] border border-[#24303A] rounded-[4px] p-3">
        <div className="text-[11px] uppercase tracking-wider text-[#8FA0AE] mb-2">Recent Commands</div>
        {history.length === 0 ? (
          <p className="text-xs text-[#8FA0AE]">No commands executed yet.</p>
        ) : (
          <ul className="space-y-1 text-xs font-mono-data">
            {history.map((item, idx) => (
              <li key={idx} className="truncate text-[#E9EDF0] border-b border-[#24303A]/50 pb-1">
                {item}
              </li>
            ))}
          </ul>
        )}
      </div>
    </div>
  )
}
