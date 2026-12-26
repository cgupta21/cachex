export function CachexLogo({ size = 24 }: { size?: number }) {
  return (
    <svg width={size} height={size} viewBox="0 0 28 28" fill="none" aria-label="CACHEX logo">
      <rect x="3" y="4" width="22" height="5" rx="1.5" fill="#46E6B0" />
      <rect x="3" y="11.5" width="22" height="5" rx="1.5" fill="#151C22" stroke="#46E6B0" strokeWidth="1.5" />
      <rect x="3" y="19" width="22" height="5" rx="1.5" fill="#151C22" stroke="#24303A" strokeWidth="1.5" />
      <rect x="6" y="13.2" width="6" height="1.6" rx="0.5" fill="#46E6B0" />
    </svg>
  )
}

export function MemoryPulse() {
  return (
    <div className="flex flex-col items-center justify-center gap-4 min-h-screen bg-[#0C1013]">
      <div className="flex items-end gap-1.5 h-8" role="status" aria-label="Initializing CACHEX Control Room">
        <div className="w-2 h-4 rounded-[2px] bg-[#46E6B0] memory-pulse-bar" style={{ animationDelay: '0ms' }} />
        <div className="w-2 h-7 rounded-[2px] bg-[#46E6B0] memory-pulse-bar" style={{ animationDelay: '150ms' }} />
        <div className="w-2 h-5 rounded-[2px] bg-[#46E6B0] memory-pulse-bar" style={{ animationDelay: '300ms' }} />
        <div className="w-2 h-8 rounded-[2px] bg-[#46E6B0] memory-pulse-bar" style={{ animationDelay: '450ms' }} />
      </div>
      <div className="flex items-center gap-2 text-xs tracking-widest uppercase text-[#8FA0AE] font-mono-data">
        <CachexLogo size={18} />
        <span>Initializing CACHEX Control Room</span>
      </div>
    </div>
  )
}
