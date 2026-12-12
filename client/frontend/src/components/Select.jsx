import React, { useState, useRef, useEffect } from 'react'
import ReactDOM from 'react-dom'
import { ChevronDown } from 'lucide-react'

function Select({ value, onChange, options, placeholder, name, className }) {
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState({ top: 0, left: 0, width: 0, dropUp: false })
  const ref = useRef(null)
  const dropRef = useRef(null)

  // Close on click outside
  useEffect(() => {
    if (!open) return
    const handle = (e) => {
      if (ref.current && !ref.current.contains(e.target) &&
          dropRef.current && !dropRef.current.contains(e.target)) {
        setOpen(false)
      }
    }
    document.addEventListener('mousedown', handle)
    return () => document.removeEventListener('mousedown', handle)
  }, [open])

  // Position the dropdown relative to the trigger using fixed positioning
  useEffect(() => {
    if (!open || !ref.current) return
    const rect = ref.current.getBoundingClientRect()
    const spaceBelow = window.innerHeight - rect.bottom
    const dropUp = spaceBelow < 200
    setPos({
      top: dropUp ? rect.top : rect.bottom + 4,
      left: rect.left,
      width: rect.width,
      dropUp,
    })
  }, [open])

  // Close on scroll of an ANCESTOR (any page scroll would misalign the dropdown).
  // Ignore scrolls that originate inside the dropdown itself so users can scroll
  // through long proxy lists without the dropdown snapping shut.
  useEffect(() => {
    if (!open) return
    const handle = (e) => {
      if (dropRef.current && dropRef.current.contains(e.target)) {
        return
      }
      setOpen(false)
    }
    window.addEventListener('scroll', handle, true)
    return () => window.removeEventListener('scroll', handle, true)
  }, [open])

  const selected = options.find(o => o.value === value)

  const dropdown = open ? ReactDOM.createPortal(
    <div
      ref={dropRef}
      className="fixed z-[9999] bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg py-1 max-h-48 overflow-auto"
      style={{
        left: pos.left,
        width: pos.width,
        ...(pos.dropUp
          ? { bottom: window.innerHeight - pos.top + 4 }
          : { top: pos.top }),
      }}
    >
      {placeholder && (
        <button
          type="button"
          onClick={() => {
            onChange({ target: { name, value: '' } })
            setOpen(false)
          }}
          className={`w-full px-3 py-1.5 text-left text-[0.8125rem] transition-colors ${
            !value ? 'text-eclipse-text bg-eclipse-bg-card' : 'text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card'
          }`}
        >
          {placeholder}
        </button>
      )}
      {options.map((opt) => (
        <button
          key={opt.value}
          type="button"
          onClick={() => {
            onChange({ target: { name, value: opt.value } })
            setOpen(false)
          }}
          className={`w-full px-3 py-1.5 text-left text-[0.8125rem] transition-colors ${
            value === opt.value
              ? 'text-eclipse-purple-light bg-eclipse-purple/10'
              : 'text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card'
          }`}
        >
          {opt.label}
        </button>
      ))}
    </div>,
    document.body
  ) : null

  return (
    <div ref={ref} className={`relative ${className || ''}`}>
      <button
        type="button"
        onClick={() => setOpen(!open)}
        className="w-full flex items-center justify-between bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-left transition-colors focus:outline-none focus:border-eclipse-purple/40"
      >
        <span className={selected ? 'text-eclipse-text' : 'text-eclipse-text-dim'}>
          {selected ? selected.label : (placeholder || 'Select...')}
        </span>
        <ChevronDown size={13} className={`text-eclipse-text-dim transition-transform ${open ? 'rotate-180' : ''}`} />
      </button>
      {dropdown}
    </div>
  )
}

export default Select
