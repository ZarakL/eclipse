import React, { useEffect, useRef, useState } from 'react';
import { X, ScrollText } from 'lucide-react';

function AccountLogModal({ accountID, email, entries, onClose }) {
  const bodyRef = useRef(null);
  const [autoScroll, setAutoScroll] = useState(true);

  useEffect(() => {
    if (autoScroll && bodyRef.current) {
      bodyRef.current.scrollTop = bodyRef.current.scrollHeight;
    }
  }, [entries.length, autoScroll]);

  const handleScroll = () => {
    const el = bodyRef.current;
    if (!el) return;
    const atBottom = el.scrollHeight - el.scrollTop - el.clientHeight < 20;
    setAutoScroll(atBottom);
  };

  const formatTime = (ts) => {
    try {
      return new Date(ts).toLocaleTimeString([], { hour12: false });
    } catch {
      return '';
    }
  };

  const levelClass = (level) => {
    switch (level) {
      case 'error': return 'text-red-400';
      case 'warn': return 'text-amber-300';
      case 'success': return 'text-emerald-400';
      default: return 'text-eclipse-text';
    }
  };

  return (
    <div
      className="fixed inset-0 bg-black/50 backdrop-blur-sm z-50 flex items-center justify-center p-4"
      onClick={(e) => { if (e.target === e.currentTarget) onClose(); }}
    >
      <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl w-full max-w-2xl max-h-[80vh] flex flex-col shadow-2xl">
        <div className="px-4 py-3 border-b border-eclipse-border flex items-center justify-between">
          <div className="flex items-center gap-2 min-w-0">
            <ScrollText className="w-4 h-4 text-eclipse-purple-light shrink-0" />
            <span className="text-sm font-medium text-eclipse-text truncate">{email || accountID}</span>
            <span className="text-[0.6875rem] text-eclipse-text-dim shrink-0">
              {entries.length} {entries.length === 1 ? 'entry' : 'entries'}
            </span>
          </div>
          <button
            onClick={onClose}
            className="p-1 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
            title="Close"
          >
            <X size={16} />
          </button>
        </div>
        <div
          ref={bodyRef}
          onScroll={handleScroll}
          className="flex-1 overflow-auto p-3 font-mono text-[0.75rem] leading-relaxed bg-eclipse-bg"
        >
          {entries.length === 0 ? (
            <div className="text-eclipse-text-dim text-center py-8">
              No log entries yet — start a login flow to see activity.
            </div>
          ) : (
            entries.map((e, i) => (
              <div key={i} className={`flex gap-2 py-0.5 ${levelClass(e.level)}`}>
                <span className="text-eclipse-text-dim shrink-0 w-16">{formatTime(e.ts)}</span>
                <span className="break-words whitespace-pre-wrap">{e.msg}</span>
              </div>
            ))
          )}
        </div>
        <div className="px-4 py-2 border-t border-eclipse-border flex items-center justify-between text-[0.6875rem] text-eclipse-text-dim">
          <span>{autoScroll ? 'Auto-scrolling' : 'Scroll paused (scroll to bottom to resume)'}</span>
          <span>Live</span>
        </div>
      </div>
    </div>
  );
}

export default AccountLogModal;
