import React, { useState, useEffect, useMemo } from 'react';
import { Plus, Trash2, LogIn, X, Save, Mail, StopCircle, Zap, KeyRound, Pencil, Upload, ScrollText, Search } from 'lucide-react';
import ConfirmDialog from '../components/ConfirmDialog';
import Select from '../components/Select';
import AccountLogModal from '../components/AccountLogModal';
import {
  GetAllAccounts,
  CreateAccount,
  DeleteAccount,
  UpdateAccountProxy,
  UpdateAccountCredentials,
  ClearAccountLogin,
  LoginAccount,
  RequestOTPLogin,
  CancelOTPLogin,
  MassOTPLogin,
  CancelMassOTPLogin,
  CancelSingleMassOTPAccount,
  RequestOTPLoginAPI,
  CancelOTPLoginAPI,
  CancelPasswordLoginAPI,
  PasswordLoginAPI,
  BulkRequestOTPLoginAPI,
  BulkPasswordLoginAPI,
  BulkCreateAccounts,
  GetAllAccountGroups,
  CreateAccountGroup,
  DeleteAccountGroup,
  AddAccountToGroup,
  RemoveAccountFromGroup,
  GetAllProxyGroups,
  StartLoginShapeHarvester,
  StopLoginShapeHarvester,
  GetLoginShapeStatus
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

function Accounts() {
  const [accounts, setAccounts] = useState([]);
  const [groups, setGroups] = useState([]);
  const [proxyGroups, setProxyGroups] = useState([]);
  const [selectedGroup, setSelectedGroup] = useState(null);
  const [showModal, setShowModal] = useState(false);
  const [showGroupModal, setShowGroupModal] = useState(false);
  const [newGroupName, setNewGroupName] = useState('');
  const [editingAccount, setEditingAccount] = useState(null);
  const [modalMode, setModalMode] = useState('create'); // 'create', 'edit'
  const [formData, setFormData] = useState({
    email: '',
    password: '',
    proxy: 'localhost'
  });
  const [dialog, setDialog] = useState(null);
  const [contextMenu, setContextMenu] = useState(null);
  const [lastSelectedIndex, setLastSelectedIndex] = useState(null);

  // OTP Login state
  const [otpLoading, setOtpLoading] = useState(false);

  // Mass OTP state
  const [selectedAccounts, setSelectedAccounts] = useState(new Set());
  const [massOTPRunning, setMassOTPRunning] = useState(false);
  const [massOTPStatus, setMassOTPStatus] = useState({}); // {accountID: {status, error?, email?}}
  const [activeOTPLogins, setActiveOTPLogins] = useState(new Set()); // accounts with pending OTP sessions

  // Bulk proxy assignment modal
  const [showBulkProxyModal, setShowBulkProxyModal] = useState(false);
  const [bulkProxyValue, setBulkProxyValue] = useState('localhost');
  const [bulkProxyTargets, setBulkProxyTargets] = useState([]); // snapshot of account IDs

  // Request-based (ClearCaptcha) login state — all run concurrently.
  const [accountStatuses, setAccountStatuses] = useState({}); // {accountID: "sending OTP..."}
  const [loginQueue, setLoginQueue] = useState({ running: '', runningKind: '', queue: [], active: {} });
  const [accountLogs, setAccountLogs] = useState({}); // {accountID: [entries]}
  const [accountErrors, setAccountErrors] = useState({}); // sticky error messages, cleared on re-enqueue
  const [showLogModal, setShowLogModal] = useState(null); // accountID whose log is open

  const [searchQuery, setSearchQuery] = useState('');

  // Login Shape Harvester state (top-of-tab global controls)
  const [lsWorkers, setLsWorkers] = useState(3);
  const [lsProxyGroupId, setLsProxyGroupId] = useState('');
  const [lsRunning, setLsRunning] = useState(false);
  const [lsTokenCount, setLsTokenCount] = useState(0);

  // Bulk import state
  const [showBulkImportModal, setShowBulkImportModal] = useState(false);
  const [bulkImportText, setBulkImportText] = useState('');

  const loadProxyGroups = async () => {
    try {
      const data = await GetAllProxyGroups();
      setProxyGroups(data || []);
    } catch (err) {
      console.error('Failed to load proxy groups:', err);
    }
  };

  const proxyOptions = useMemo(() => {
    const options = [];
    (proxyGroups || []).forEach(group => {
      if ((group.proxies || []).length > 0) {
        options.push({
          label: `${group.name} (${group.proxies.length} proxies)`,
          value: `group:${group.id}`
        });
      }
    });
    return options;
  }, [proxyGroups]);

  useEffect(() => {
    loadAccounts();
    loadGroups();
    loadProxyGroups();

    // Event listeners for real-time updates
    window.runtime.EventsOn('accounts:updated', () => loadAccounts());
    window.runtime.EventsOn('account:login:complete', (accountID) => {
      setAccountStatuses(prev => { const next = {...prev}; delete next[accountID]; return next; });
      loadAccounts();
    });
    EventsOn('account_groups:updated', loadGroups);

    // Live status updates during request-login flow
    EventsOn('account:status', (data) => {
      const { accountID, status } = data || {};
      if (accountID) {
        if (status) {
          setAccountStatuses(prev => ({ ...prev, [accountID]: status }));
        } else {
          setAccountStatuses(prev => { const next = {...prev}; delete next[accountID]; return next; });
        }
      }
    });

    // Login queue snapshot — drives Queued / Running badge + stop button state
    EventsOn('login:queue', (data) => {
      setLoginQueue(data || { running: '', runningKind: '', queue: [] });
    });

    // Per-account log append stream — accumulates history for the log modal
    EventsOn('account:log:append', (entry) => {
      if (!entry?.accountID) return;
      setAccountLogs(prev => {
        const existing = prev[entry.accountID] || [];
        const next = [...existing, entry];
        if (next.length > 500) next.shift();
        return { ...prev, [entry.accountID]: next };
      });
      if (entry.level === 'error') {
        setAccountErrors(prev => ({ ...prev, [entry.accountID]: entry.msg }));
      }
    });

    // Explicit error clear (fired when user re-enqueues an errored account)
    EventsOn('account:error:clear', (accountID) => {
      if (!accountID) return;
      setAccountErrors(prev => { const next = {...prev}; delete next[accountID]; return next; });
    });

    // IMAP auto-fetch events — refresh accounts on success, and clear
    // browser-based OTP tracking (activeOTPLogins still exists for the
    // browser Rod flow, unrelated to the new queue-driven request flows).
    EventsOn('otp:auto-fetch:success', (data) => {
      const completedId = data?.accountID || null;
      if (completedId) {
        setActiveOTPLogins(prev => {
          const next = new Set(prev);
          next.delete(completedId);
          return next;
        });
      }
      loadAccounts();
    });
    EventsOn('otp:auto-fetch:failed', () => {
      // Queue-based flow: nothing to clean up; state is fully derived from loginQueue.
    });

    // Mass OTP events
    EventsOn('mass-otp:started', () => {
      setMassOTPRunning(true);
    });
    EventsOn('mass-otp:status', (data) => {
      setMassOTPStatus(prev => ({
        ...prev,
        [data.accountID]: { status: data.status, error: data.error, email: data.email }
      }));
    });
    EventsOn('mass-otp:completed', (data) => {
      setMassOTPRunning(false);
      setSelectedAccounts(new Set());
      setMassOTPStatus({});
      loadAccounts();
    });

    return () => {
      window.runtime.EventsOff('accounts:updated');
      window.runtime.EventsOff('account:login:complete');
      EventsOff('account_groups:updated');
      EventsOff('otp:auto-fetch:success');
      EventsOff('otp:auto-fetch:failed');
      EventsOff('account:status');
      EventsOff('login:queue');
      EventsOff('account:log:append');
      EventsOff('account:error:clear');
      EventsOff('mass-otp:started');
      EventsOff('mass-otp:status');
      EventsOff('mass-otp:completed');
    };
  }, []);

  // Poll login shape harvester status every 5s
  useEffect(() => {
    const poll = async () => {
      try {
        const s = await GetLoginShapeStatus();
        setLsRunning(s?.running || false);
        setLsTokenCount(s?.tokenCount || 0);
      } catch (_) {}
    };
    poll();
    const id = setInterval(poll, 5000);
    return () => clearInterval(id);
  }, []);

  const loadAccounts = async () => {
    try {
      const data = await GetAllAccounts();
      setAccounts(data || []);
    } catch (err) {
      console.error('Failed to load accounts:', err);
    }
  };

  const loadGroups = async () => {
    try {
      const data = await GetAllAccountGroups();
      setGroups(data || []);
    } catch (err) {
      console.error('Failed to load account groups:', err);
    }
  };

  const handleCreate = () => {
    setEditingAccount(null);
    setModalMode('create');
    setFormData({
      email: '',
      password: '',
      proxy: 'localhost'
    });
    setShowModal(true);
  };

  const handleEditAccount = (account) => {
    setEditingAccount(account);
    setModalMode('edit');
    setFormData({
      email: account.email || '',
      password: '', // never pre-fill; blank means "keep current"
      proxy: account.login_proxy || 'localhost'
    });
    setShowModal(true);
  };

  const handleSave = async () => {
    try {
      if (modalMode === 'create') {
        await CreateAccount(formData.email, formData.password, formData.proxy);
      } else if (modalMode === 'edit') {
        // Update credentials first (email/password), then proxy if changed
        await UpdateAccountCredentials(editingAccount.id, formData.email, formData.password);
        if (formData.proxy !== (editingAccount.login_proxy || 'localhost')) {
          await UpdateAccountProxy(editingAccount.id, formData.proxy);
        }
      }
      setShowModal(false);
      loadAccounts();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to save account: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleLogin = async (accountId) => {
    try {
      await LoginAccount(accountId);
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to login: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleClearLogin = async (accountId) => {
    setDialog({
      title: 'Clear Login',
      message: 'Clear login for this account? You will need to log in again.',
      confirmText: 'Clear',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await ClearAccountLogin(accountId);
          loadAccounts();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to clear login: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleDelete = async (accountId) => {
    setDialog({
      title: 'Delete Account',
      message: 'Delete this account? This action cannot be undone.',
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteAccount(accountId);
          loadAccounts();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete account: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleOTPLogin = async (accountId, email) => {
    setOtpLoading(true);
    try {
      await RequestOTPLogin(accountId);
      setActiveOTPLogins(prev => new Set(prev).add(accountId));
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to request OTP: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    } finally {
      setOtpLoading(false);
    }
  };

  const handleStopOTPLogin = async (accountId) => {
    try {
      await CancelOTPLogin(accountId);
    } catch (err) {
      console.error('Failed to cancel OTP login:', err);
    }
    setActiveOTPLogins(prev => {
      const next = new Set(prev);
      next.delete(accountId);
      return next;
    });
  };

  // Login active helpers — all logins run concurrently, no queue.
  const isQueueRunning = (id) => !!(loginQueue.active && loginQueue.active[id]);
  const queuePosition = (_id) => 0; // no queue
  const isQueued = (_id) => false;
  const queueKindFor = (id) => (loginQueue.active && loginQueue.active[id]) || '';

  // Request-based OTP login (ClearCaptcha, no browser) — enqueues on backend
  const handleAPIOTPLogin = async (accountId) => {
    try {
      await RequestOTPLoginAPI(accountId);
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to request OTP: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleStopAPIOTPLogin = async (accountId) => {
    try {
      await CancelOTPLoginAPI(accountId);
    } catch (err) {
      console.error('Failed to cancel request-OTP login:', err);
    }
  };

  // Request-based password login (ClearCaptcha, no browser) — enqueues on backend
  const handleAPIPasswordLogin = async (accountId) => {
    try {
      await PasswordLoginAPI(accountId);
    } catch (err) {
      setDialog({ title: 'Password Login Failed', message: `${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleStopAPIPasswordLogin = async (accountId) => {
    try {
      await CancelPasswordLoginAPI(accountId);
    } catch (err) {
      console.error('Failed to cancel request-password login:', err);
    }
  };

  // Bulk request-based flows — launch all selected accounts concurrently.
  const handleBulkRequestOTP = async () => {
    if (selectedAccounts.size === 0) return;
    const ids = Array.from(selectedAccounts);
    try {
      await BulkRequestOTPLoginAPI(ids);
    } catch (err) {
      setDialog({ title: 'Error', message: `Bulk OTP enqueue failed: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleBulkPassword = async () => {
    if (selectedAccounts.size === 0) return;
    const ids = Array.from(selectedAccounts);
    try {
      const result = await BulkPasswordLoginAPI(ids);
      const enqueued = result?.enqueued || 0;
      const skipped = result?.skipped || [];
      // Only show a dialog if anything was skipped — silent success otherwise.
      if (skipped.length > 0) {
        const lines = skipped.slice(0, 15).map(s => `• ${s.email || '(unknown)'} — ${s.reason}`);
        let msg = `Enqueued ${enqueued} account${enqueued === 1 ? '' : 's'}.\n\nSkipped ${skipped.length}:\n${lines.join('\n')}`;
        if (skipped.length > 15) msg += `\n…and ${skipped.length - 15} more`;
        setDialog({ title: 'Bulk Password Login', message: msg, confirmText: 'OK', onConfirm: () => setDialog(null) });
      }
    } catch (err) {
      setDialog({ title: 'Error', message: `Bulk password enqueue failed: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleStopSingleMassOTP = async (accountId) => {
    try {
      await CancelSingleMassOTPAccount(accountId);
    } catch (err) {
      console.error('Failed to cancel mass OTP for account:', err);
    }
  };


  // Selection handlers (click-based, matches Tasks page)
  const handleAccountClick = (account, index, event) => {
    if (event.ctrlKey || event.metaKey) {
      setSelectedAccounts(prev => {
        const next = new Set(prev);
        if (next.has(account.id)) next.delete(account.id);
        else next.add(account.id);
        return next;
      });
      setLastSelectedIndex(index);
    } else if (event.shiftKey && lastSelectedIndex !== null) {
      const start = Math.min(lastSelectedIndex, index);
      const end = Math.max(lastSelectedIndex, index);
      const rangeIds = filteredAccounts.slice(start, end + 1).map(a => a.id);
      setSelectedAccounts(prev => new Set([...prev, ...rangeIds]));
    } else {
      if (selectedAccounts.size === 1 && selectedAccounts.has(account.id)) {
        setSelectedAccounts(new Set());
        setLastSelectedIndex(null);
      } else {
        setSelectedAccounts(new Set([account.id]));
        setLastSelectedIndex(index);
      }
    }
  };

  const handleMassOTPLogin = async () => {
    if (selectedAccounts.size === 0) return;
    setMassOTPStatus({});
    try {
      await MassOTPLogin(Array.from(selectedAccounts));
    } catch (err) {
      setDialog({ title: 'Error', message: `Mass OTP login failed: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleCancelMassOTP = async () => {
    try {
      await CancelMassOTPLogin();
    } catch (err) {
      console.error('Failed to cancel mass OTP:', err);
    }
  };

  // Mass OTP status badge for table rows
  const getMassOTPBadge = (accountId) => {
    const s = massOTPStatus[accountId];
    if (!s) return null;
    const badges = {
      queued: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-gray-400/10 text-gray-400 border border-gray-400/20">Queued</span>,
      launching: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-blue-400/10 text-blue-400 border border-blue-400/20 animate-pulse">Logging in...</span>,
      waiting_otp: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-eclipse-purple/10 text-eclipse-purple-light border border-eclipse-purple/20 animate-pulse">Waiting for code...</span>,
      verifying: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-amber-400/10 text-amber-400 border border-amber-400/20 animate-pulse">Submitting code...</span>,
      success: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-emerald-400/10 text-emerald-400 border border-emerald-400/20">Logged In</span>,
      failed: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-red-400/10 text-red-400 border border-red-400/20">Login failed</span>,
      cancelled: <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-gray-400/10 text-gray-400 border border-gray-400/20">Stopped</span>,
    };
    return badges[s.status] || null;
  };

  // Queue position badge — shown when an account is waiting in the login queue.
  const getQueueBadge = (accountId) => {
    const pos = queuePosition(accountId);
    if (pos === 0) return null;
    return (
      <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-gray-400/10 text-gray-400 border border-gray-400/20">
        Queued #{pos}
      </span>
    );
  };

  // Sticky error badge — shown after retries are exhausted, cleared on re-enqueue.
  const getErrorBadge = (accountId) => {
    const msg = accountErrors[accountId];
    if (!msg) return null;
    return (
      <span
        className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium bg-red-400/10 text-red-400 border border-red-400/20"
        title={msg}
      >
        Error
      </span>
    );
  };

  const handleInputChange = (e) => {
    setFormData({
      ...formData,
      [e.target.name]: e.target.value
    });
  };

  const handleCreateGroup = async () => {
    if (!newGroupName.trim()) {
      setDialog({ title: 'Missing Name', message: 'Please enter a group name.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    try {
      await CreateAccountGroup(newGroupName);
      setShowGroupModal(false);
      setNewGroupName('');
      loadGroups();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to create group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleDeleteGroup = async (groupID) => {
    const group = groups.find(g => g.id === groupID);
    setDialog({
      title: 'Delete Group',
      message: `Delete "${group?.name || 'this group'}"? Accounts will not be deleted, only the group.`,
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteAccountGroup(groupID);
          if (selectedGroup === groupID) {
            setSelectedGroup(null);
          }
          loadGroups();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  // Filter accounts by selected group, then by search query
  const filteredAccounts = (() => {
    let result = selectedGroup
      ? accounts.filter(a => {
          const group = groups.find(g => g.id === selectedGroup);
          return group?.account_ids?.includes(a.id);
        })
      : accounts;
    if (searchQuery.trim()) {
      const q = searchQuery.toLowerCase();
      result = result.filter(a =>
        (a.email && a.email.toLowerCase().includes(q)) ||
        (a.password && a.password.toLowerCase().includes(q))
      );
    }
    return result;
  })();

  const getStatusBadge = (status) => {
    const config = {
      'logged_in': { dot: 'bg-emerald-400', text: 'Logged In', color: 'text-emerald-400' },
      'logged_out': { dot: 'bg-eclipse-text-dim', text: 'Logged Out', color: 'text-eclipse-text-dim' },
      'expired': { dot: 'bg-amber-400', text: 'Expired', color: 'text-amber-400' }
    };
    const c = config[status] || config['logged_out'];
    return (
      <span className={`inline-flex items-center gap-1.5 text-[0.75rem] ${c.color}`}>
        <span className={`w-1.5 h-1.5 rounded-full ${c.dot}`} />
        {c.text}
      </span>
    );
  };

  const formatLastLogin = (timestamp) => {
    if (!timestamp) return 'Never';
    const date = new Date(timestamp);
    return date.toLocaleString();
  };

  const loggedInCount = filteredAccounts.filter(a => a.status === 'logged_in').length;

  const handleLoginShapeToggle = async () => {
    if (lsRunning) {
      await StopLoginShapeHarvester();
      setLsRunning(false);
    } else {
      try {
        await StartLoginShapeHarvester(lsWorkers, lsProxyGroupId);
        setLsRunning(true);
      } catch (err) {
        console.error('Failed to start login shape harvester:', err);
      }
    }
  };

  return (
    <div className="h-full flex flex-col bg-eclipse-bg">
      {/* Login Shape Harvester panel */}
      <div className="px-4 pt-4 pb-0">
        <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl px-4 py-3 flex items-center gap-4">
          <div className="flex items-center gap-2 shrink-0">
            <div className={`w-2 h-2 rounded-full ${lsRunning ? 'bg-green-400' : 'bg-eclipse-text-dim'}`} />
            <span className="font-mono text-[0.625rem] text-eclipse-text-dim tracking-wider uppercase">Login Shape Harvester</span>
          </div>
          <div className="flex items-center gap-2 flex-1">
            <span className="text-xs text-eclipse-text-dim whitespace-nowrap">Proxy Group</span>
            <select
              value={lsProxyGroupId}
              onChange={e => setLsProxyGroupId(e.target.value)}
              disabled={lsRunning}
              className="bg-eclipse-bg border border-eclipse-border rounded px-2 py-1 text-xs text-eclipse-text min-w-[160px] disabled:opacity-50"
            >
              <option value="">— no proxy —</option>
              {proxyGroups.filter(g => (g.proxies || []).length > 0).map(g => (
                <option key={g.id} value={g.id}>{g.name} ({g.proxies.length})</option>
              ))}
            </select>
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <span className="text-xs text-eclipse-text-dim">Workers</span>
            <input
              type="number"
              min={1}
              max={10}
              value={lsWorkers}
              onChange={e => setLsWorkers(Math.min(10, Math.max(1, parseInt(e.target.value) || 1)))}
              disabled={lsRunning}
              className="bg-eclipse-bg border border-eclipse-border rounded px-2 py-1 text-xs text-eclipse-text w-14 text-center disabled:opacity-50"
            />
          </div>
          <div className="flex items-center gap-2 shrink-0">
            <span className="text-xs text-eclipse-text-dim">Tokens</span>
            <span className="font-mono text-xs text-eclipse-text bg-eclipse-bg border border-eclipse-border rounded px-2 py-1 min-w-[3rem] text-center">{lsTokenCount}</span>
          </div>
          <button
            onClick={handleLoginShapeToggle}
            className={`shrink-0 px-3 py-1.5 rounded text-xs font-medium transition-colors ${
              lsRunning
                ? 'bg-red-600/80 hover:bg-red-600 text-white'
                : 'bg-eclipse-purple hover:bg-eclipse-purple-dark text-white'
            }`}
          >
            {lsRunning ? 'Stop' : 'Start'}
          </button>
        </div>
      </div>

      {/* Content — Groups + Table side by side */}
      <div className="flex-1 flex gap-4 p-4 min-h-0">
        {/* Groups Card */}
        <div className="w-48 shrink-0">
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl flex flex-col h-full overflow-hidden">
            {/* Groups Header */}
            <div className="px-3 py-2.5 border-b border-eclipse-border flex items-center justify-between">
              <span className="font-mono text-[0.625rem] text-eclipse-text-dim tracking-wider uppercase">Groups</span>
              <button
                onClick={() => setShowGroupModal(true)}
                className="w-5 h-5 flex items-center justify-center rounded bg-eclipse-purple hover:bg-eclipse-purple-dark transition-colors"
              >
                <Plus className="w-3 h-3 text-white" strokeWidth={2} />
              </button>
            </div>

            {/* Group List */}
            <div className="flex-1 overflow-auto py-1">
              {/* All Accounts */}
              <button
                onClick={() => setSelectedGroup(null)}
                className={`w-full px-3 py-2 text-left transition-colors ${
                  !selectedGroup
                    ? 'bg-eclipse-purple/10'
                    : 'hover:bg-eclipse-bg-card'
                }`}
              >
                <div className="flex items-center justify-between">
                  <span className="text-[0.8125rem] font-medium text-eclipse-text">All Accounts</span>
                  <span className="text-[0.6875rem] text-eclipse-text-dim">{accounts.length}</span>
                </div>
              </button>

              {/* Dynamic Groups */}
              {groups.map((group) => {
                const groupAccounts = accounts.filter(a =>
                  group.account_ids?.includes(a.id)
                );

                return (
                  <button
                    key={group.id}
                    onClick={() => setSelectedGroup(group.id)}
                    className={`w-full px-3 py-2 text-left group transition-colors ${
                      selectedGroup === group.id
                        ? 'bg-eclipse-purple/10 border-l-2 border-l-eclipse-purple'
                        : 'border-l-2 border-l-transparent hover:bg-eclipse-bg-card'
                    }`}
                  >
                    <div className="flex items-center justify-between relative">
                      <span className="text-[0.8125rem] font-medium text-eclipse-text">{group.name}</span>
                      <span className="text-[0.6875rem] text-eclipse-text-dim group-hover:opacity-0 transition-opacity">{groupAccounts.length}</span>
                      <button
                        onClick={(e) => {
                          e.stopPropagation();
                          handleDeleteGroup(group.id);
                        }}
                        className="absolute right-0 opacity-0 group-hover:opacity-100 p-0.5 text-red-400 hover:bg-red-500/20 rounded transition-all"
                        title="Delete group"
                      >
                        <Trash2 className="w-3 h-3" />
                      </button>
                    </div>
                  </button>
                );
              })}
            </div>
          </div>
        </div>

        {/* Table Card */}
        <div className="flex-1 min-w-0 overflow-auto" onClick={(e) => {
          setContextMenu(null);
          if (e.target === e.currentTarget) {
            setSelectedAccounts(new Set());
            setLastSelectedIndex(null);
          }
        }}>
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl overflow-hidden">
            {/* Table Header */}
            <div className="px-4 py-2.5 border-b border-eclipse-border flex items-center justify-between">
              <div className="flex items-center gap-3">
                <span className="text-xs text-eclipse-text-dim">
                  {filteredAccounts.length} total · {loggedInCount} logged in
                  {selectedAccounts.size > 0 && <> · <span className="text-eclipse-purple-light">{selectedAccounts.size} selected</span></>}
                </span>
                {selectedAccounts.size > 1 && !massOTPRunning && (
                  <>
                    <button
                      onClick={handleMassOTPLogin}
                      className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
                    >
                      Mass OTP ({selectedAccounts.size})
                    </button>
                    <button
                      onClick={handleBulkRequestOTP}
                      className="px-3 py-1.5 text-xs bg-amber-500/80 hover:bg-amber-500 text-white rounded-lg transition-colors"
                      title="Enqueue request-based OTP login for each selected account (serialized)"
                    >
                      Bulk Request OTP ({selectedAccounts.size})
                    </button>
                    <button
                      onClick={handleBulkPassword}
                      className="px-3 py-1.5 text-xs bg-emerald-500/80 hover:bg-emerald-500 text-white rounded-lg transition-colors"
                      title="Enqueue request-based password login for each selected account (serialized)"
                    >
                      Bulk Password ({selectedAccounts.size})
                    </button>
                  </>
                )}
                {massOTPRunning && (
                  <button
                    onClick={handleCancelMassOTP}
                    className="px-3 py-1.5 text-xs bg-red-500/80 hover:bg-red-500 text-white rounded-lg transition-colors"
                  >
                    Stop All
                  </button>
                )}
                {loginQueue.active && Object.keys(loginQueue.active).length > 0 && (
                  <span className="text-[0.6875rem] text-eclipse-text-dim">
                    {Object.keys(loginQueue.active).length} login{Object.keys(loginQueue.active).length > 1 ? 's' : ''} running
                  </span>
                )}
              </div>
              <div className="flex gap-1.5 items-center">
                <div className="relative">
                  <Search className="absolute left-2 top-1/2 -translate-y-1/2 text-eclipse-text-dim pointer-events-none" size={11} />
                  <input
                    type="text"
                    placeholder="Search accounts..."
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    className="pl-6 pr-3 py-1 bg-eclipse-bg border border-eclipse-border rounded-lg text-xs text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-purple transition-colors w-44"
                  />
                </div>
                <button
                  onClick={() => { setBulkImportText(''); setShowBulkImportModal(true); }}
                  className="flex items-center gap-1.5 px-2.5 py-1 text-xs bg-eclipse-bg-card hover:bg-eclipse-bg-elevated text-eclipse-text border border-eclipse-border rounded-lg transition-colors"
                >
                  <Upload size={12} />
                  Import
                </button>
                <button
                  onClick={handleCreate}
                  className="flex items-center gap-1.5 px-2.5 py-1 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
                >
                  <Plus size={12} />
                  Add Account
                </button>
              </div>
            </div>

            {filteredAccounts.length === 0 ? (
              <div className="text-center py-12 text-eclipse-text-secondary">
                <p className="text-sm mb-1">{searchQuery.trim() ? 'No accounts match your search' : 'No accounts in this group'}</p>
                <p className="text-xs text-eclipse-text-dim">{searchQuery.trim() ? 'Try a different search term' : 'Create an account or add existing accounts to this group'}</p>
              </div>
            ) : (
              <table className="w-full">
                <thead className="bg-eclipse-bg-elevated sticky top-0">
                  <tr>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Email</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Status</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Last Login</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Proxy</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredAccounts.map((account, index) => (
                    <tr
                      key={account.id}
                      className={`border-t border-eclipse-border transition-colors cursor-pointer select-none ${
                        selectedAccounts.has(account.id)
                          ? 'bg-eclipse-purple/10'
                          : 'hover:bg-eclipse-bg-card'
                      }`}
                      onClick={(e) => {
                        if (e.target.tagName !== 'BUTTON' && !e.target.closest('button') && !e.target.closest('.select-trigger')) {
                          handleAccountClick(account, index, e);
                        }
                      }}
                      onContextMenu={(e) => {
                        e.preventDefault();
                        if (!selectedAccounts.has(account.id)) {
                          setSelectedAccounts(new Set([account.id]));
                          setLastSelectedIndex(index);
                        }
                        setContextMenu({ x: e.clientX, y: e.clientY });
                      }}
                    >
                      <td className="px-4 py-2.5 text-[0.8125rem] font-medium text-eclipse-text">{account.email}</td>
                      <td className="px-4 py-2.5">
                        <div className="flex flex-col gap-1">
                          {/* Priority: running live status > queue position > sticky error > base status */}
                          {isQueueRunning(account.id) && accountStatuses[account.id] ? (
                            <span className="inline-flex items-center gap-1 text-[0.6875rem] text-amber-300">
                              <span className="w-1.5 h-1.5 rounded-full bg-amber-400 animate-pulse" />
                              {accountStatuses[account.id]}
                            </span>
                          ) : isQueued(account.id) ? (
                            getQueueBadge(account.id)
                          ) : accountErrors[account.id] ? (
                            getErrorBadge(account.id)
                          ) : accountStatuses[account.id] ? (
                            <span className="inline-flex items-center gap-1 text-[0.6875rem] text-amber-300">
                              <span className="w-1.5 h-1.5 rounded-full bg-amber-400 animate-pulse" />
                              {accountStatuses[account.id]}
                            </span>
                          ) : (
                            getStatusBadge(account.status)
                          )}
                          {getMassOTPBadge(account.id)}
                        </div>
                      </td>
                      <td className="px-4 py-2.5 text-[0.8125rem] text-eclipse-text-secondary">
                        {formatLastLogin(account.last_login_at)}
                      </td>
                      <td className="px-4 py-2.5">
                        <Select
                          value={account.login_proxy || 'localhost'}
                          onChange={async (e) => {
                            try {
                              await UpdateAccountProxy(account.id, e.target.value);
                              loadAccounts();
                            } catch (err) {
                              console.error('Failed to update proxy:', err);
                            }
                          }}
                          options={[{ value: 'localhost', label: 'localhost' }, ...proxyOptions]}
                        />
                      </td>
                      <td className="px-4 py-2.5">
                        <div className="flex gap-0.5">
                          <button
                            onClick={() => handleLogin(account.id)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                            title="Manual Login"
                          >
                            <LogIn size={13} />
                          </button>
                          {(() => {
                            const massStatus = massOTPStatus[account.id]?.status;
                            const isMassActive = massStatus && ['queued', 'launching', 'waiting_otp', 'verifying'].includes(massStatus);
                            if (isMassActive) {
                              return (
                                <button
                                  onClick={() => handleStopSingleMassOTP(account.id)}
                                  className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                                  title="Stop Login"
                                >
                                  <StopCircle size={13} />
                                </button>
                              );
                            }
                            if (activeOTPLogins.has(account.id)) {
                              return (
                                <button
                                  onClick={() => handleStopOTPLogin(account.id)}
                                  className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                                  title="Stop OTP Login"
                                >
                                  <X size={13} />
                                </button>
                              );
                            }
                            return (
                              <button
                                onClick={() => handleOTPLogin(account.id, account.email)}
                                disabled={otpLoading}
                                className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors disabled:opacity-50"
                                title="OTP Login (browser)"
                              >
                                <Mail size={13} />
                              </button>
                            );
                          })()}
                          {(() => {
                            const kind = queueKindFor(account.id);
                            const inOtpQueue = kind === 'request-otp';
                            if (inOtpQueue) {
                              return (
                                <button
                                  onClick={() => handleStopAPIOTPLogin(account.id)}
                                  className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                                  title="Stop Request OTP Login"
                                >
                                  <X size={13} />
                                </button>
                              );
                            }
                            return (
                              <button
                                onClick={() => handleAPIOTPLogin(account.id)}
                                className="p-1.5 text-eclipse-text-dim hover:text-amber-300 hover:bg-amber-500/10 rounded transition-colors"
                                title="Request OTP Login (API)"
                              >
                                <Zap size={13} />
                              </button>
                            );
                          })()}
                          {(() => {
                            const kind = queueKindFor(account.id);
                            const inPwQueue = kind === 'request-password';
                            if (inPwQueue) {
                              return (
                                <button
                                  onClick={() => handleStopAPIPasswordLogin(account.id)}
                                  className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                                  title="Stop Request Password Login"
                                >
                                  <X size={13} />
                                </button>
                              );
                            }
                            return (
                              <button
                                onClick={() => handleAPIPasswordLogin(account.id)}
                                className="p-1.5 text-eclipse-text-dim hover:text-emerald-300 hover:bg-emerald-500/10 rounded transition-colors"
                                title="Request Password Login (API)"
                              >
                                <KeyRound size={13} />
                              </button>
                            );
                          })()}
                          <button
                            onClick={() => setShowLogModal(account.id)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-purple-light hover:bg-eclipse-purple/10 rounded transition-colors"
                            title="View Log"
                          >
                            <ScrollText size={13} />
                          </button>
                          <button
                            onClick={() => handleEditAccount(account)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                            title="Edit Account"
                          >
                            <Pencil size={13} />
                          </button>
                          <button
                            onClick={() => handleClearLogin(account.id)}
                            className="px-1.5 py-1 text-[0.6875rem] text-eclipse-text-dim hover:text-eclipse-text rounded transition-colors"
                            title="Clear Login"
                          >
                            Clear
                          </button>
                          <button
                            onClick={() => handleDelete(account.id)}
                            className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                            title="Delete"
                          >
                            <Trash2 size={13} />
                          </button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </div>
        </div>
      </div>

      {/* Right-Click Context Menu */}
      {contextMenu && (
        <div className="fixed z-50" style={{ left: contextMenu.x, top: contextMenu.y }}>
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg py-1 min-w-[150px]"
            onClick={() => setContextMenu(null)}
          >
            <button
              onClick={async () => {
                const ids = Array.from(selectedAccounts);
                const emails = ids
                  .map(id => accounts.find(a => a.id === id)?.email)
                  .filter(Boolean);
                if (emails.length === 0) return;
                const text = emails.join('\n');
                try {
                  await navigator.clipboard.writeText(text);
                  setDialog({
                    title: 'Copied',
                    message: emails.length === 1
                      ? `Copied email to clipboard:\n${emails[0]}`
                      : `Copied ${emails.length} emails to clipboard (one per line).`,
                    confirmText: 'OK',
                    onConfirm: () => setDialog(null),
                  });
                } catch (err) {
                  setDialog({ title: 'Copy Failed', message: `${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
                }
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Copy Email{selectedAccounts.size > 1 ? `s (${selectedAccounts.size})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                const ids = Array.from(selectedAccounts);
                Promise.all(ids.map(id => handleOTPLogin(id, accounts.find(a => a.id === id)?.email)));
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              OTP Login{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <button
              onClick={() => {
                const ids = Array.from(selectedAccounts);
                Promise.all(ids.map(id => handleAPIOTPLogin(id, accounts.find(a => a.id === id)?.email)));
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Request OTP Login{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <button
              onClick={() => {
                Promise.all(Array.from(selectedAccounts).map(id => handleAPIPasswordLogin(id)));
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Request Password Login{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <button
              onClick={() => {
                Promise.all(Array.from(selectedAccounts).map(id => handleLogin(id)));
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Manual Login{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <button
              onClick={() => {
                const ids = Array.from(selectedAccounts);
                const count = ids.length;
                setContextMenu(null);
                setDialog({
                  title: 'Clear Login',
                  message: count === 1
                    ? 'Clear login for this account? You will need to log in again.'
                    : `Clear login for ${count} accounts? You will need to log in again.`,
                  confirmText: 'Clear',
                  variant: 'destructive',
                  onConfirm: async () => {
                    setDialog(null);
                    await Promise.all(ids.map(id => ClearAccountLogin(id).catch(err => console.error(err))));
                    loadAccounts();
                  }
                });
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Clear Login{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                // Snapshot the selection so the modal is stable even if selection changes underneath
                const ids = Array.from(selectedAccounts);
                setBulkProxyTargets(ids);
                // Seed picker with the first selected account's current proxy (falls back to localhost)
                const first = accounts.find(a => a.id === ids[0]);
                setBulkProxyValue(first?.login_proxy || 'localhost');
                setContextMenu(null);
                setShowBulkProxyModal(true);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Set Proxy{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                const count = selectedAccounts.size;
                setContextMenu(null);
                setDialog({
                  title: 'Delete Accounts',
                  message: `Delete ${count} account${count > 1 ? 's' : ''}? This cannot be undone.`,
                  confirmText: 'Delete',
                  variant: 'destructive',
                  onConfirm: async () => {
                    setDialog(null);
                    await Promise.all(Array.from(selectedAccounts).map(id => DeleteAccount(id)));
                    loadAccounts();
                    setSelectedAccounts(new Set());
                  }
                });
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-red-400/80 hover:text-red-400 hover:bg-red-500/10 transition-colors"
            >
              Delete{selectedAccounts.size > 1 ? ` (${selectedAccounts.size})` : ''}
            </button>
          </div>
        </div>
      )}
      {contextMenu && (
        <div className="fixed inset-0 z-40" onClick={() => setContextMenu(null)} onContextMenu={(e) => { e.preventDefault(); setContextMenu(null); }} />
      )}

      {/* Modal */}
      {showModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-sm w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            {/* Header */}
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border shrink-0">
              <h2 className="text-sm font-semibold text-eclipse-text">
                {modalMode === 'create' ? 'Create Account' : 'Edit Account'}
              </h2>
              <button
                onClick={() => setShowModal(false)}
                className="text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              >
                <X size={16} />
              </button>
            </div>

            {/* Scrollable Body */}
            <div className="overflow-y-auto px-5 py-4 space-y-3">
              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Email
                </label>
                <input
                  type="email"
                  name="email"
                  value={formData.email}
                  onChange={handleInputChange}
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200"
                  placeholder="account@example.com"
                />
              </div>

              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Password
                </label>
                <input
                  type="password"
                  name="password"
                  value={formData.password}
                  onChange={handleInputChange}
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200"
                  placeholder={modalMode === 'edit' ? 'Leave blank to keep current' : '••••••••'}
                />
              </div>

              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Login Proxy
                </label>
                <input
                  type="text"
                  name="proxy"
                  value={formData.proxy}
                  onChange={handleInputChange}
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200"
                  placeholder="localhost or proxy:port"
                />
              </div>
            </div>

            {/* Footer */}
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end shrink-0">
              <button
                onClick={() => setShowModal(false)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={handleSave}
                className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                <Save size={13} />
                {modalMode === 'create' ? 'Create Account' : 'Save Changes'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Group Creation Modal */}
      {showGroupModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-sm w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            {/* Header */}
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border shrink-0">
              <h2 className="text-sm font-semibold text-eclipse-text">Create Account Group</h2>
              <button
                onClick={() => {
                  setShowGroupModal(false);
                  setNewGroupName('');
                }}
                className="text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              >
                <X size={16} />
              </button>
            </div>

            {/* Body */}
            <div className="overflow-y-auto px-5 py-4 space-y-3">
              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Group Name
                </label>
                <input
                  type="text"
                  value={newGroupName}
                  onChange={(e) => setNewGroupName(e.target.value)}
                  placeholder="e.g., Main, Secondary"
                  className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200"
                  autoFocus
                  onKeyPress={(e) => {
                    if (e.key === 'Enter') handleCreateGroup();
                  }}
                />
              </div>
            </div>

            {/* Footer */}
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end shrink-0">
              <button
                onClick={() => {
                  setShowGroupModal(false);
                  setNewGroupName('');
                }}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={handleCreateGroup}
                className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                <Plus size={13} />
                Create Group
              </button>
            </div>
          </div>
        </div>
      )}

      {/* OTP Verification is now handled by the global OTPPanel component */}

      {/* Bulk Import Modal */}
      {showBulkImportModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-md w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border shrink-0">
              <h2 className="text-sm font-semibold text-eclipse-text">Import Accounts</h2>
              <button onClick={() => setShowBulkImportModal(false)} className="text-eclipse-text-dim hover:text-eclipse-text transition-colors">
                <X size={16} />
              </button>
            </div>
            <div className="px-5 py-4 space-y-3">
              <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                Paste accounts (one per line, email:password)
              </label>
              <textarea
                value={bulkImportText}
                onChange={(e) => setBulkImportText(e.target.value)}
                rows={10}
                className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-[0.8125rem] text-eclipse-text font-mono focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none transition-all duration-200 resize-none"
                placeholder={"email1@example.com:password1\nemail2@example.com:password2"}
              />
              <p className="text-[0.625rem] text-eclipse-text-secondary">
                {bulkImportText.split('\n').filter(l => l.trim() && l.includes(':')).length} valid lines detected
              </p>
            </div>
            <div className="px-5 py-3 border-t border-eclipse-border flex gap-2 justify-end shrink-0">
              <button onClick={() => setShowBulkImportModal(false)} className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors">
                Cancel
              </button>
              <button
                onClick={async () => {
                  try {
                    // Pass the currently-viewed group so imported accounts land there
                    // instead of only showing up under "All Accounts".
                    const count = await BulkCreateAccounts(bulkImportText, selectedGroup || '');
                    setShowBulkImportModal(false);
                    setDialog({ title: 'Import Complete', message: `Successfully imported ${count} accounts.`, confirmText: 'OK', onConfirm: () => setDialog(null) });
                    loadAccounts();
                  } catch (err) {
                    setDialog({ title: 'Import Failed', message: `${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
                  }
                }}
                className="flex items-center gap-1.5 px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                <Upload size={13} />
                Import Accounts
              </button>
            </div>
          </div>
        </div>
      )}

      {dialog && <ConfirmDialog title={dialog.title} message={dialog.message} confirmText={dialog.confirmText} variant={dialog.variant} onConfirm={dialog.onConfirm} onCancel={() => setDialog(null)} />}
      {showLogModal && (
        <AccountLogModal
          accountID={showLogModal}
          email={accounts.find(a => a.id === showLogModal)?.email || ''}
          entries={accountLogs[showLogModal] || []}
          onClose={() => setShowLogModal(null)}
        />
      )}
      {showBulkProxyModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50" onClick={(e) => { if (e.target === e.currentTarget) setShowBulkProxyModal(false); }}>
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-sm w-full border border-eclipse-border shadow-lg flex flex-col">
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border">
              <h2 className="text-sm font-semibold text-eclipse-text">Set Proxy</h2>
              <button onClick={() => setShowBulkProxyModal(false)} className="text-eclipse-text-dim hover:text-eclipse-text">
                <X size={16} />
              </button>
            </div>
            <div className="px-5 py-4 space-y-3">
              <p className="text-[0.75rem] text-eclipse-text-secondary">
                Assign a proxy to {bulkProxyTargets.length} account{bulkProxyTargets.length === 1 ? '' : 's'}. Choose a proxy group to rotate login attempts through, or localhost for direct.
              </p>
              <Select
                value={bulkProxyValue}
                onChange={(e) => setBulkProxyValue(e.target.value)}
                options={[{ value: 'localhost', label: 'localhost' }, ...proxyOptions]}
              />
            </div>
            <div className="flex gap-2 justify-end px-5 py-3 border-t border-eclipse-border">
              <button
                onClick={() => setShowBulkProxyModal(false)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={async () => {
                  const ids = bulkProxyTargets;
                  const results = await Promise.allSettled(ids.map(id => UpdateAccountProxy(id, bulkProxyValue)));
                  const failed = results.filter(r => r.status === 'rejected').length;
                  const updated = results.length - failed;
                  setShowBulkProxyModal(false);
                  loadAccounts();
                  if (failed > 0) {
                    setDialog({ title: 'Partial Update', message: `Updated ${updated} account${updated === 1 ? '' : 's'}, ${failed} failed.`, confirmText: 'OK', onConfirm: () => setDialog(null) });
                  }
                }}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                Apply
              </button>
            </div>
          </div>
        </div>
      )}
    </div>
  );
}

export default Accounts;
