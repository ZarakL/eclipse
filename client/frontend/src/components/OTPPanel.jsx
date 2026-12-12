import React, { useState, useEffect } from 'react';
import { Mail, X, Check, AlertCircle, Loader2, ChevronDown, ChevronUp } from 'lucide-react';
import {
  VerifyOTPLogin,
  CancelOTPLogin,
  VerifyOTPLoginAPI,
  CancelOTPLoginAPI,
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

function OTPPanel() {
  const [pendingOTPs, setPendingOTPs] = useState({});
  const [expanded, setExpanded] = useState(null);
  const [minimized, setMinimized] = useState(false);

  useEffect(() => {
    const onOTPRequested = (data) => {
      const { accountID, email, source } = typeof data === 'object'
        ? data
        : { accountID: data, email: '', source: 'browser' };
      setPendingOTPs(prev => ({
        ...prev,
        [accountID]: {
          email: email || accountID,
          autoFetching: false,
          code: '',
          error: '',
          status: 'waiting',
          source: source || 'browser',
        }
      }));
    };

    const onAutoFetchStarted = (accountID) => {
      setPendingOTPs(prev => {
        if (!prev[accountID]) return prev;
        return { ...prev, [accountID]: { ...prev[accountID], autoFetching: true } };
      });
    };

    const onAutoFetchSuccess = (data) => {
      const accountID = data?.accountID || data;
      setPendingOTPs(prev => {
        const next = { ...prev };
        delete next[accountID];
        return next;
      });
    };

    const onAutoFetchFailed = (accountID) => {
      setPendingOTPs(prev => {
        if (!prev[accountID]) return prev;
        return { ...prev, [accountID]: { ...prev[accountID], autoFetching: false, status: 'manual' } };
      });
    };

    const onLoginComplete = (accountID) => {
      setPendingOTPs(prev => {
        const next = { ...prev };
        delete next[accountID];
        return next;
      });
    };

    EventsOn('otp:requested', onOTPRequested);
    EventsOn('otp:auto-fetch:started', onAutoFetchStarted);
    EventsOn('otp:auto-fetch:success', onAutoFetchSuccess);
    EventsOn('otp:auto-fetch:failed', onAutoFetchFailed);
    EventsOn('otp:dismiss', onLoginComplete);

    return () => {
      EventsOff('otp:requested');
      EventsOff('otp:auto-fetch:started');
      EventsOff('otp:auto-fetch:success');
      EventsOff('otp:auto-fetch:failed');
      EventsOff('otp:dismiss');
    };
  }, []);

  const handleCodeChange = (accountID, value) => {
    const clean = value.replace(/\D/g, '').slice(0, 8);
    setPendingOTPs(prev => ({
      ...prev,
      [accountID]: { ...prev[accountID], code: clean, error: '' }
    }));
  };

  const handleVerify = async (accountID) => {
    const entry = pendingOTPs[accountID];
    if (!entry || !entry.code || entry.code.length < 4) return;

    setPendingOTPs(prev => ({
      ...prev,
      [accountID]: { ...prev[accountID], status: 'verifying' }
    }));

    try {
      if (entry.source === 'api') {
        await VerifyOTPLoginAPI(accountID, entry.code);
      } else {
        await VerifyOTPLogin(accountID, entry.code);
      }
      setPendingOTPs(prev => {
        const next = { ...prev };
        delete next[accountID];
        return next;
      });
    } catch (err) {
      setPendingOTPs(prev => ({
        ...prev,
        [accountID]: { ...prev[accountID], error: `${err}`, status: 'manual' }
      }));
    }
  };

  const handleCancel = async (accountID) => {
    const entry = pendingOTPs[accountID];
    try {
      if (entry?.source === 'api') {
        await CancelOTPLoginAPI(accountID);
      } else {
        await CancelOTPLogin(accountID);
      }
    } catch {
      // Session might already be gone
    }
    setPendingOTPs(prev => {
      const next = { ...prev };
      delete next[accountID];
      return next;
    });
    if (expanded === accountID) setExpanded(null);
  };

  const entries = Object.entries(pendingOTPs);
  if (entries.length === 0) return null;

  const autoFetchingCount = entries.filter(([, e]) => e.autoFetching).length;
  const manualCount = entries.filter(([, e]) => e.status === 'manual').length;

  return (
    <div
      className="fixed bottom-4 right-4 z-50 flex flex-col w-72 rounded-lg overflow-hidden shadow-2xl"
      style={{
        maxHeight: 'calc(100vh - 6rem)',
        background: 'var(--color-surface, #111827)',
        border: '1px solid var(--color-border, rgba(255,255,255,0.08))',
      }}
    >
      {/* Header */}
      <div
        onClick={() => setMinimized(m => !m)}
        style={{
          display: 'flex',
          alignItems: 'center',
          justifyContent: 'space-between',
          padding: '8px 12px',
          borderBottom: minimized ? 'none' : '1px solid var(--color-border, rgba(255,255,255,0.08))',
          background: 'var(--color-bg, #0d1117)',
          flexShrink: 0,
          cursor: 'pointer',
          userSelect: 'none',
        }}
      >
        <div style={{ display: 'flex', alignItems: 'center', gap: 7 }}>
          <Mail size={13} style={{ color: 'var(--color-accent-light, #a78bfa)' }} />
          <span style={{
            fontSize: 11,
            fontWeight: 600,
            color: 'var(--color-text, #e5e7eb)',
            letterSpacing: '0.04em',
          }}>
            OTP REQUESTS
          </span>
        </div>
        <div style={{ display: 'flex', alignItems: 'center', gap: 6 }}>
          {manualCount > 0 && (
            <span style={{
              fontSize: 10,
              color: '#f87171',
              background: 'rgba(248,113,113,0.12)',
              border: '1px solid rgba(248,113,113,0.25)',
              borderRadius: 10,
              padding: '1px 7px',
              fontWeight: 600,
            }}>
              {manualCount} manual
            </span>
          )}
          <span style={{
            fontSize: 10,
            color: 'var(--color-accent-light, #a78bfa)',
            background: 'var(--color-accent-subtle, rgba(167,139,250,0.1))',
            border: '1px solid var(--color-accent-border, rgba(167,139,250,0.2))',
            borderRadius: 10,
            padding: '1px 7px',
            fontWeight: 600,
          }}>
            {entries.length}
          </span>
          <span style={{ color: 'var(--color-text-muted, #6b7280)', display: 'flex', alignItems: 'center' }}>
            {minimized ? <ChevronUp size={13} /> : <ChevronDown size={13} />}
          </span>
        </div>
      </div>

      {/* Summary row when many accounts are checking */}
      {!minimized && autoFetchingCount > 0 && (
        <div style={{
          display: 'flex',
          alignItems: 'center',
          gap: 6,
          padding: '5px 12px',
          borderBottom: '1px solid var(--color-border, rgba(255,255,255,0.06))',
          background: 'rgba(167,139,250,0.04)',
          flexShrink: 0,
        }}>
          <Loader2 size={11} style={{ color: 'var(--color-accent-light, #a78bfa)', flexShrink: 0 }} className="animate-spin" />
          <span style={{ fontSize: 10, color: 'var(--color-text-muted, #6b7280)' }}>
            Auto-fetching OTP for {autoFetchingCount} account{autoFetchingCount !== 1 ? 's' : ''}…
          </span>
        </div>
      )}

      {/* Scrollable card list */}
      {!minimized && <div style={{ overflowY: 'auto', flex: 1 }}>
        {entries.map(([accountID, entry]) => (
          <div
            key={accountID}
            style={{
              borderBottom: '1px solid var(--color-border, rgba(255,255,255,0.06))',
            }}
          >
            {/* Row */}
            <div
              style={{
                display: 'flex',
                alignItems: 'center',
                padding: '6px 12px',
                gap: 8,
                cursor: 'pointer',
                transition: 'background 120ms',
              }}
              onClick={() => setExpanded(expanded === accountID ? null : accountID)}
              onMouseEnter={e => e.currentTarget.style.background = 'rgba(255,255,255,0.03)'}
              onMouseLeave={e => e.currentTarget.style.background = 'transparent'}
            >
              {/* Status icon */}
              <div style={{ flexShrink: 0 }}>
                {entry.autoFetching ? (
                  <Loader2 size={13} style={{ color: 'var(--color-accent-light, #a78bfa)' }} className="animate-spin" />
                ) : entry.status === 'verifying' ? (
                  <Loader2 size={13} style={{ color: '#fbbf24' }} className="animate-spin" />
                ) : entry.error ? (
                  <AlertCircle size={13} style={{ color: '#f87171' }} />
                ) : entry.status === 'manual' ? (
                  <Mail size={13} style={{ color: '#34d399' }} />
                ) : (
                  <Mail size={13} style={{ color: 'var(--color-text-muted, #6b7280)' }} />
                )}
              </div>

              {/* Email */}
              <span style={{
                flex: 1,
                fontSize: 11,
                color: entry.error
                  ? '#f87171'
                  : entry.status === 'manual'
                  ? '#34d399'
                  : 'var(--color-text, #e5e7eb)',
                overflow: 'hidden',
                textOverflow: 'ellipsis',
                whiteSpace: 'nowrap',
                fontFamily: 'ui-monospace, monospace',
              }}>
                {entry.email}
              </span>

              {/* Status label */}
              {entry.autoFetching && (
                <span style={{ fontSize: 10, color: 'var(--color-text-muted, #6b7280)', flexShrink: 0 }}>
                  checking…
                </span>
              )}
              {entry.status === 'manual' && !entry.autoFetching && (
                <span style={{ fontSize: 10, color: '#34d399', flexShrink: 0 }}>
                  enter code
                </span>
              )}

              {/* Cancel */}
              <button
                onClick={e => { e.stopPropagation(); handleCancel(accountID); }}
                title="Cancel"
                style={{
                  background: 'transparent',
                  border: 'none',
                  cursor: 'pointer',
                  color: 'var(--color-text-muted, #6b7280)',
                  padding: '2px 3px',
                  borderRadius: 3,
                  display: 'flex',
                  alignItems: 'center',
                  flexShrink: 0,
                  transition: 'color 120ms',
                }}
                onMouseEnter={e => e.currentTarget.style.color = '#f87171'}
                onMouseLeave={e => e.currentTarget.style.color = 'var(--color-text-muted, #6b7280)'}
              >
                <X size={11} />
              </button>
            </div>

            {/* Expanded code entry */}
            {expanded === accountID && (
              <div style={{
                padding: '0 12px 10px',
                borderTop: '1px solid var(--color-border, rgba(255,255,255,0.06))',
                paddingTop: 8,
              }}>
                {entry.error && (
                  <p style={{
                    fontSize: 10,
                    color: '#f87171',
                    marginBottom: 6,
                    overflow: 'hidden',
                    textOverflow: 'ellipsis',
                    whiteSpace: 'nowrap',
                  }} title={entry.error}>
                    {entry.error}
                  </p>
                )}
                <div style={{ display: 'flex', gap: 6 }}>
                  <input
                    type="text"
                    value={entry.code}
                    onChange={e => handleCodeChange(accountID, e.target.value)}
                    placeholder="Enter code"
                    autoFocus
                    onKeyPress={e => { if (e.key === 'Enter') handleVerify(accountID); }}
                    style={{
                      flex: 1,
                      background: 'var(--color-bg, #0d1117)',
                      border: '1px solid var(--color-border, rgba(255,255,255,0.1))',
                      borderRadius: 5,
                      padding: '5px 10px',
                      color: 'var(--color-text, #e5e7eb)',
                      fontSize: 13,
                      fontFamily: 'ui-monospace, monospace',
                      letterSpacing: '0.15em',
                      textAlign: 'center',
                      outline: 'none',
                    }}
                  />
                  <button
                    onClick={() => handleVerify(accountID)}
                    disabled={!entry.code || entry.code.length < 4 || entry.status === 'verifying'}
                    style={{
                      padding: '5px 12px',
                      background: '#059669',
                      border: 'none',
                      borderRadius: 5,
                      color: '#fff',
                      fontSize: 12,
                      cursor: 'pointer',
                      display: 'flex',
                      alignItems: 'center',
                      opacity: (!entry.code || entry.code.length < 4 || entry.status === 'verifying') ? 0.4 : 1,
                      transition: 'opacity 120ms',
                    }}
                  >
                    {entry.status === 'verifying' ? <Loader2 size={13} className="animate-spin" /> : <Check size={13} />}
                  </button>
                </div>
              </div>
            )}
          </div>
        ))}
      </div>}
    </div>
  );
}

export default OTPPanel;
