import React from 'react'

function ConfirmDialog({ title, message, confirmText, cancelText, onConfirm, onCancel, variant }) {
  const isDestructive = variant === 'destructive'

  return (
    <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-[60]">
      <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-2xl p-5 max-w-sm w-full shadow-lg">
        <h3 className="text-sm font-semibold text-eclipse-text mb-1.5">{title || 'Confirm'}</h3>
        <p className="text-[0.8125rem] text-eclipse-text-secondary leading-relaxed mb-5">{message}</p>
        <div className="flex gap-2 justify-end">
          <button
            onClick={onCancel}
            className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
          >
            {cancelText || 'Cancel'}
          </button>
          <button
            onClick={onConfirm}
            className={`px-3 py-1.5 text-xs text-white rounded-lg transition-colors ${
              isDestructive
                ? 'bg-red-500/80 hover:bg-red-500'
                : 'bg-eclipse-purple hover:bg-eclipse-purple-dark'
            }`}
          >
            {confirmText || 'Confirm'}
          </button>
        </div>
      </div>
    </div>
  )
}

export default ConfirmDialog
