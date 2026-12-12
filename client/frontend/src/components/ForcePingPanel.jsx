import React, { useState, useRef, useCallback, useEffect } from 'react';
import { Send, X, Minus, GripVertical } from 'lucide-react';
import { ForcePingSKU } from '../../wailsjs/go/main/App';

function ForcePingPanel({ onDock }) {
  const [skuInput, setSkuInput] = useState('');
  const [isLoading, setIsLoading] = useState(false);
  const [minimized, setMinimized] = useState(false);
  const [position, setPosition] = useState({ x: window.innerWidth - 360, y: 80 });
  const [dragging, setDragging] = useState(false);
  const dragOffset = useRef({ x: 0, y: 0 });
  const panelRef = useRef(null);

  const handleForcePing = async () => {
    if (!skuInput.trim()) return;

    const tcins = skuInput
      .split('+')
      .map((s) => s.trim())
      .filter((s) => s);

    if (tcins.length === 0) return;

    setIsLoading(true);
    try {
      await ForcePingSKU(tcins);
      setSkuInput('');
    } catch (err) {
      alert(`Failed to ping SKUs: ${err}`);
    } finally {
      setIsLoading(false);
    }
  };

  const onMouseDown = useCallback((e) => {
    if (e.target.closest('textarea, button, input')) return;
    setDragging(true);
    dragOffset.current = {
      x: e.clientX - position.x,
      y: e.clientY - position.y,
    };
    e.preventDefault();
  }, [position]);

  useEffect(() => {
    if (!dragging) return;

    const onMouseMove = (e) => {
      setPosition({
        x: Math.max(0, Math.min(window.innerWidth - 320, e.clientX - dragOffset.current.x)),
        y: Math.max(0, Math.min(window.innerHeight - 60, e.clientY - dragOffset.current.y)),
      });
    };

    const onMouseUp = () => setDragging(false);

    window.addEventListener('mousemove', onMouseMove);
    window.addEventListener('mouseup', onMouseUp);
    return () => {
      window.removeEventListener('mousemove', onMouseMove);
      window.removeEventListener('mouseup', onMouseUp);
    };
  }, [dragging]);

  return (
    <div
      ref={panelRef}
      className="fixed z-50 w-80 select-none"
      style={{ left: position.x, top: position.y }}
    >
      <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg overflow-hidden">
        {/* Title bar — draggable */}
        <div
          className="flex items-center justify-between px-3 py-2 border-b border-eclipse-border cursor-move"
          onMouseDown={onMouseDown}
        >
          <div className="flex items-center gap-2">
            <GripVertical size={12} className="text-eclipse-text-dim" />
            <Send size={12} className="text-eclipse-purple" />
            <span className="text-xs font-medium text-eclipse-text">Force Ping</span>
          </div>
          <div className="flex items-center gap-1">
            <button
              onClick={() => setMinimized(!minimized)}
              className="p-1 rounded hover:bg-eclipse-bg-card text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              title={minimized ? 'Expand' : 'Minimize'}
            >
              <Minus size={12} />
            </button>
            <button
              onClick={onDock}
              className="p-1 rounded hover:bg-eclipse-bg-card text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              title="Dock back to Tools page"
            >
              <X size={12} />
            </button>
          </div>
        </div>

        {/* Body */}
        {!minimized && (
          <div className="p-3 space-y-2">
            <textarea
              value={skuInput}
              onChange={(e) => setSkuInput(e.target.value)}
              placeholder={"SKUs (use + for multi-cart)\n12345678+87654321"}
              rows={3}
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-[0.8125rem] text-eclipse-text font-mono focus:border-eclipse-purple/40 focus:outline-none transition-colors resize-none"
              onKeyDown={(e) => {
                if (e.key === 'Enter' && (e.ctrlKey || e.metaKey)) {
                  e.preventDefault();
                  handleForcePing();
                }
              }}
            />
            <div className="flex items-center justify-between">
              <span className="text-[10px] text-eclipse-text-dim">Ctrl+Enter to send</span>
              <button
                onClick={handleForcePing}
                disabled={isLoading || !skuInput.trim()}
                className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors disabled:opacity-40 disabled:cursor-not-allowed"
              >
                <Send size={12} />
                {isLoading ? 'Pinging...' : 'Ping'}
              </button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}

export default ForcePingPanel;
