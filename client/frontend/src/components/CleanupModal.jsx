import React from 'react'
import { Loader2, CheckCircle, X, Trash2 } from 'lucide-react'

function CleanupModal({ isOpen, onClose, current, total, cleaned, skipped, isComplete, message }) {
  if (!isOpen) return null

  const progress = total > 0 ? (current / total) * 100 : 0

  return (
    <div className="fixed inset-0 bg-black/50 flex items-center justify-center z-50">
      <div className="bg-eclipse-slate border border-eclipse-border rounded-2xl w-full max-w-md mx-4 shadow-2xl">
        {/* Header */}
        <div className="flex items-center justify-between p-4 border-b border-eclipse-border">
          <div className="flex items-center space-x-3">
            <div className="w-10 h-10 rounded-lg bg-gradient-to-br from-eclipse-purple/20 to-eclipse-purple/5 border border-eclipse-purple/30 flex items-center justify-center">
              <Trash2 className="w-5 h-5 text-eclipse-purple" strokeWidth={2} />
            </div>
            <div>
              <h2 className="text-lg font-bold text-eclipse-text">Cleaning Temp Folder</h2>
              <p className="text-xs text-eclipse-text-secondary">Removing old browser profiles</p>
            </div>
          </div>
          <button
            onClick={onClose}
            className="p-1.5 hover:bg-eclipse-border/30 rounded-lg transition-colors"
            title="Close (cleanup continues in background)"
          >
            <X className="w-5 h-5 text-eclipse-text-secondary" strokeWidth={2} />
          </button>
        </div>

        {/* Content */}
        <div className="p-6">
          {/* Status Icon */}
          <div className="flex justify-center mb-6">
            {isComplete ? (
              <div className="w-16 h-16 rounded-full bg-eclipse-success/20 flex items-center justify-center">
                <CheckCircle className="w-10 h-10 text-eclipse-success" strokeWidth={2} />
              </div>
            ) : (
              <div className="w-16 h-16 rounded-full bg-eclipse-purple/20 flex items-center justify-center">
                <Loader2 className="w-10 h-10 text-eclipse-purple animate-spin" strokeWidth={2} />
              </div>
            )}
          </div>

          {/* Progress Text */}
          <div className="text-center mb-4">
            {isComplete ? (
              <>
                <p className="text-eclipse-text font-medium mb-1">{message}</p>
                <p className="text-eclipse-text-secondary text-sm">
                  Cleanup complete
                </p>
              </>
            ) : (
              <>
                <p className="text-eclipse-text font-medium mb-1">
                  Cleaning profile {current} of {total}...
                </p>
                <p className="text-eclipse-text-secondary text-sm">
                  {cleaned} cleaned, {skipped} skipped (in use)
                </p>
              </>
            )}
          </div>

          {/* Progress Bar */}
          <div className="w-full bg-eclipse-border rounded-full h-2 overflow-hidden">
            <div
              className={`h-full transition-all duration-300 ${
                isComplete
                  ? 'bg-gradient-to-r from-eclipse-success to-green-400'
                  : 'bg-gradient-to-r from-eclipse-purple to-purple-400'
              }`}
              style={{ width: `${progress}%` }}
            />
          </div>

          {/* Stats */}
          {(cleaned > 0 || skipped > 0) && (
            <div className="flex justify-center space-x-6 mt-4">
              <div className="text-center">
                <p className="text-2xl font-bold text-eclipse-success">{cleaned}</p>
                <p className="text-xs text-eclipse-text-secondary uppercase tracking-wide">Cleaned</p>
              </div>
              <div className="text-center">
                <p className="text-2xl font-bold text-eclipse-warning">{skipped}</p>
                <p className="text-xs text-eclipse-text-secondary uppercase tracking-wide">Skipped</p>
              </div>
            </div>
          )}
        </div>

        {/* Footer */}
        {isComplete && (
          <div className="p-4 border-t border-eclipse-border">
            <button
              onClick={onClose}
              className="w-full px-4 py-2.5 bg-gradient-to-r from-eclipse-purple to-eclipse-purple-dark hover:from-eclipse-purple-dark hover:to-eclipse-purple text-white rounded-lg text-sm font-semibold transition-all"
            >
              Done
            </button>
          </div>
        )}
      </div>
    </div>
  )
}

export default CleanupModal
