import React, { useState, useEffect, useRef, useMemo } from 'react';
import { Plus, Play, Square, Trash2, Edit2, X, Save, FileText, Check, RefreshCw } from 'lucide-react';
import ConfirmDialog from '../components/ConfirmDialog';
import Select from '../components/Select';
import {
  GetAllTasks,
  GetAllAccounts,
  GetAllProfiles,
  GetAllProfileGroups,
  GetAllProxyGroups,
  CreateTask,
  CreateTestAndCancelTask,
  BulkCreateTestAndCancelTasksMatchProfile,
  CreateMonitorTask,
  BulkCreateTasksMatchProfile,
  UpdateTask,
  UpdateTaskProxyGroup,
  StartTask,
  StopTask,
  DeleteTask,
  ClearTaskData,
  UpdateTaskSKUList,
  GetAllTaskGroups,
  CreateTaskGroup,
  DeleteTaskGroup,
  AddTaskToGroup,
  RemoveTaskFromGroup,
  GetTaskLogs,
  BulkUpdateTasks,
  BulkUpdateMonitorTasks,
  SetTaskType,
  RestartTask,
  GetMasterAddressProfiles,
  BulkMoveTasksToGroup
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

function Tasks() {
  const [tasks, setTasks] = useState([]);
  const [groups, setGroups] = useState([]);
  const [selectedGroup, setSelectedGroup] = useState(null);
  const [accounts, setAccounts] = useState([]);
  const [profiles, setProfiles] = useState([]);
  const [profileGroups, setProfileGroups] = useState([]);
  const [proxyGroups, setProxyGroups] = useState([]);
  const [showModal, setShowModal] = useState(false);
  const [showGroupModal, setShowGroupModal] = useState(false);
  const [showLogModal, setShowLogModal] = useState(false);
  const [currentTaskLogs, setCurrentTaskLogs] = useState([]);
  const [selectedTaskForLogs, setSelectedTaskForLogs] = useState(null);
  const [newGroupName, setNewGroupName] = useState('');
  const [editingTask, setEditingTask] = useState(null);
  const [inStockCycleIdx, setInStockCycleIdx] = useState(0);
  const [modalMode, setModalMode] = useState('create'); // 'create', 'edit'
  const [formData, setFormData] = useState({
    // Checkout task fields
    accountId: '',
    profileId: '',
    allowedSKUs: '',
    quantity: 1,
    maxCheckoutAttempts: 0,  // 0 = unlimited
    stopAfterSuccess: false,
    fastMode: false,
    stopOnATC: false,

    // 429 rate-limit retry configuration
    rateLimitRetryPerProxy: 100,
    rateLimitProxySwitches: 3,
    rateLimitProxyGroupId: '',

    // Shape block retry configuration
    shapeBlockMaxRetries: 5,

    // Post-checkout address redirect
    changeAddressOnSubmit: false,
    masterAddressProfileId: '',

    // Match-profile-to-account bulk mode
    matchProfileToAccount: false,
    matchProfileGroupIds: [], // array of profile group IDs

    // Task type fields
    taskType: 'checkout', // 'checkout' or 'monitor'

    // Monitor-specific fields
    monitorMode: 'local', // 'serverside' or 'local'
    monitorSKUs: '',
    proxyGroupId: '',
    monitorDelay: 2000,  // Simplified config (milliseconds)
    monitorQty: 1,       // How many monitor tasks to create at once
    // Legacy fields (kept for backward compatibility)
    targetRPS: 0.5,
    initialWorkers: 5,
    maxWorkers: 50,
    minWorkers: 1
  });
  const [masterProfiles, setMasterProfiles] = useState([]);
  const [autoScroll, setAutoScroll] = useState(true);
  const logEndRef = useRef(null);
  const [selectedTasks, setSelectedTasks] = useState([]); // Array of task IDs
  const [lastSelectedIndex, setLastSelectedIndex] = useState(null);
  const [showBulkEditModal, setShowBulkEditModal] = useState(false);
  const [bulkEditTaskType, setBulkEditTaskType] = useState(''); // 'checkout' | 'monitor' | '' = type picker
  const [showBulkProxyModal, setShowBulkProxyModal] = useState(false);
  const [bulkProxyValue, setBulkProxyValue] = useState('');
  const [bulkProxyTargets, setBulkProxyTargets] = useState([]); // snapshot of task IDs
  const [contextMenu, setContextMenu] = useState(null); // { x, y }
  const [showMoveSubmenu, setShowMoveSubmenu] = useState(false);
  const [dialog, setDialog] = useState(null); // { title, message, confirmText, variant, onConfirm }
  const [bulkEditData, setBulkEditData] = useState({
    accountId: '',
    profileId: '',
    proxyGroupID: '',
    maxCheckoutAttempts: '',
    stopAfterSuccess: '',
    fastMode: '',
    stopOnATC: '',
    allowedSKUs: '',
    quantity: '',
    rateLimitRetryPerProxy: '',
    rateLimitProxySwitches: '',
    rateLimitProxyGroupId: '',
    shapeBlockMaxRetries: ''
  });
  const [bulkMonitorEditData, setBulkMonitorEditData] = useState({
    skus: '',
    proxyGroupID: '',
    monitorDelay: '',
  });

  const BULK_CHECKOUT_EMPTY = {
    accountId: '', profileId: '', proxyGroupID: '', allowedSKUs: '', quantity: '',
    maxCheckoutAttempts: '', stopAfterSuccess: '', fastMode: '', stopOnATC: '',
    rateLimitRetryPerProxy: '', rateLimitProxySwitches: '', rateLimitProxyGroupId: '',
    shapeBlockMaxRetries: ''
  };

  const resetBulkEdit = () => {
    setShowBulkEditModal(false);
    setBulkEditTaskType('');
    setBulkEditData(BULK_CHECKOUT_EMPTY);
    setBulkMonitorEditData({ skus: '', proxyGroupID: '', monitorDelay: '' });
  };

  useEffect(() => {
    loadAllData();
    loadGroups();

    // Poll status every 3 seconds
    const interval = setInterval(loadTasks, 3000);

    // Event listeners for real-time updates
    window.runtime.EventsOn('tasks:updated', () => loadTasks());
    window.runtime.EventsOn('task:status', () => loadTasks());
    EventsOn('task_groups:updated', loadGroups);
    EventsOn('accounts:updated', loadDropdownData);
    EventsOn('profiles:updated', loadDropdownData);
    EventsOn('profile_groups:updated', loadDropdownData);
    EventsOn('proxy_groups:updated', loadDropdownData);

    return () => {
      clearInterval(interval);
      window.runtime.EventsOff('tasks:updated');
      window.runtime.EventsOff('task:status');
      EventsOff('task_groups:updated');
      EventsOff('accounts:updated');
      EventsOff('profiles:updated');
      EventsOff('profile_groups:updated');
      EventsOff('proxy_groups:updated');
    };
  }, []);

  // Auto-select first group if Ungrouped is selected but empty
  useEffect(() => {
    if (!selectedGroup && groups.length > 0) {
      const grouped = new Set(groups.flatMap(g => g.task_ids || []));
      const hasUngrouped = tasks.some(t => !grouped.has(t.id));
      if (!hasUngrouped) {
        setSelectedGroup(groups[0].id);
      }
    }
  }, [selectedGroup, groups, tasks]);

  // Poll logs every 2 seconds while modal is open
  useEffect(() => {
    if (!showLogModal || !selectedTaskForLogs) {
      return;
    }

    const loadLogs = async () => {
      try {
        const logs = await GetTaskLogs(selectedTaskForLogs.id);
        setCurrentTaskLogs(logs || []);
      } catch (err) {
        console.error('Failed to refresh logs:', err);
      }
    };

    // Poll logs every 2 seconds while modal is open
    const logInterval = setInterval(loadLogs, 2000);

    return () => {
      clearInterval(logInterval);
    };
  }, [showLogModal, selectedTaskForLogs]);

  // Auto-scroll to bottom when logs update (if enabled)
  useEffect(() => {
    if (autoScroll && logEndRef.current) {
      logEndRef.current.scrollIntoView({ behavior: 'smooth' });
    }
  }, [currentTaskLogs, autoScroll]);

  const loadAllData = async () => {
    try {
      const [tasksData, accountsData, profilesData, profileGroupsData, proxyGroupsData, masterProfilesData] = await Promise.all([
        GetAllTasks(),
        GetAllAccounts(),
        GetAllProfiles(),
        GetAllProfileGroups(),
        GetAllProxyGroups(),
        GetMasterAddressProfiles()
      ]);
      setTasks(tasksData || []);
      setAccounts(accountsData || []);
      setProfiles(profilesData || []);
      setProfileGroups(profileGroupsData || []);
      setProxyGroups(proxyGroupsData || []);
      setMasterProfiles(masterProfilesData || []);
    } catch (err) {
      console.error('Failed to load data:', err);
    }
  };

  const loadDropdownData = async () => {
    try {
      const [accountsData, profilesData, profileGroupsData, proxyGroupsData, masterProfilesData] = await Promise.all([
        GetAllAccounts(),
        GetAllProfiles(),
        GetAllProfileGroups(),
        GetAllProxyGroups(),
        GetMasterAddressProfiles()
      ]);
      setAccounts(accountsData || []);
      setProfiles(profilesData || []);
      setProfileGroups(profileGroupsData || []);
      setProxyGroups(proxyGroupsData || []);
      setMasterProfiles(masterProfilesData || []);
    } catch (err) {
      console.error('Failed to refresh dropdown data:', err);
    }
  };

  const loadTasks = async () => {
    try {
      const data = await GetAllTasks();
      setTasks(data || []);
    } catch (err) {
      console.error('Failed to load tasks:', err);
    }
  };

  const loadGroups = async () => {
    try {
      const data = await GetAllTaskGroups();
      setGroups(data || []);
    } catch (err) {
      console.error('Failed to load task groups:', err);
    }
  };

  const handleCreate = () => {
    setEditingTask(null);
    setModalMode('create');
    setFormData({
      accountId: '',
      profileId: '',
      allowedSKUs: '',
      quantity: 1,
      maxCheckoutAttempts: 0,
      stopAfterSuccess: false,
      fastMode: false,
      stopOnATC: false,
      changeAddressOnSubmit: false,
      masterAddressProfileId: '',
      matchProfileToAccount: false,
      matchProfileGroupIds: [],
      taskType: 'checkout',
      monitorMode: 'local',
      monitorSKUs: '',
      proxyGroupId: '',
      targetRPS: 0.5,
      initialWorkers: 5,
      maxWorkers: 50,
      minWorkers: 1
    });
    setShowModal(true);
  };

  const handleEdit = (task) => {
    setEditingTask(task);
    setModalMode('edit');

    if (task.task_type === 'test_and_cancel') {
      setFormData({
        taskType: 'test_and_cancel',
        accountId: task.account_id,
        profileId: task.profile_id,
        allowedSKUs: task.allowed_skus ? task.allowed_skus.join(', ') : '',
        quantity: 1,
        maxCheckoutAttempts: 0,
        stopAfterSuccess: task.stop_after_success || false,
        fastMode: false,
        stopOnATC: false,
        rateLimitRetryPerProxy: task.rate_limit_retry_per_proxy != null ? task.rate_limit_retry_per_proxy : 100,
        rateLimitProxySwitches: task.rate_limit_proxy_switches != null ? task.rate_limit_proxy_switches : 3,
        rateLimitProxyGroupId: task.rate_limit_proxy_group_id || '',
        shapeBlockMaxRetries: task.shape_block_max_retries != null ? task.shape_block_max_retries : 5,
        matchProfileToAccount: false,
        matchProfileGroupIds: [],
        monitorMode: 'local',
        monitorSKUs: '',
        proxyGroupId: task.proxy_group_id || '',
        monitorDelay: 2000,
        targetRPS: 0.5,
        initialWorkers: 5,
        maxWorkers: 50,
        minWorkers: 1
      });
    } else if (task.task_type === 'monitor' && task.monitor_config) {
      setFormData({
        taskType: 'monitor',
        monitorMode: task.monitor_config.mode,
        monitorSKUs: task.monitor_config.skus ? task.monitor_config.skus.join(', ') : '',
        proxyGroupId: task.monitor_config.proxy_group_id || '',
        monitorDelay: task.monitor_config.monitor_delay || 2000,
        targetRPS: task.monitor_config.target_rps || 0.5,
        initialWorkers: task.monitor_config.initial_workers || 5,
        maxWorkers: task.monitor_config.max_workers || 50,
        minWorkers: task.monitor_config.min_workers || 1,
        accountId: '',
        profileId: '',
        allowedSKUs: '',
        quantity: 1,
        maxCheckoutAttempts: 0,
        stopAfterSuccess: false,
        matchProfileToAccount: false,
        matchProfileGroupIds: []
      });
    } else {
      setFormData({
        taskType: 'checkout',
        accountId: task.account_id,
        profileId: task.profile_id,
        allowedSKUs: task.allowed_skus ? task.allowed_skus.join(', ') : '',
        quantity: task.quantity || 1,
        maxCheckoutAttempts: task.max_checkout_attempts || 0,
        stopAfterSuccess: task.stop_after_success || false,
        fastMode: task.fast_mode || false,
        stopOnATC: task.stop_on_atc || false,
        rateLimitRetryPerProxy: task.rate_limit_retry_per_proxy != null ? task.rate_limit_retry_per_proxy : 100,
        rateLimitProxySwitches: task.rate_limit_proxy_switches != null ? task.rate_limit_proxy_switches : 3,
        rateLimitProxyGroupId: task.rate_limit_proxy_group_id || '',
        shapeBlockMaxRetries: task.shape_block_max_retries != null ? task.shape_block_max_retries : 5,
        changeAddressOnSubmit: task.change_address_on_submit || false,
        masterAddressProfileId: task.master_address_profile_id || '',
        matchProfileToAccount: false,
        matchProfileGroupIds: [],
        monitorMode: 'local',
        monitorSKUs: '',
        proxyGroupId: task.proxy_group_id || '',
        monitorDelay: 2000,
        targetRPS: 0.5,
        initialWorkers: 5,
        maxWorkers: 50,
        minWorkers: 1
      });
    }
    setShowModal(true);
  };

  const handleSave = async () => {
    try {
      // Prevent editing running tasks
      if (modalMode === 'edit' && (editingTask.status === 'running' || editingTask.status === 'waiting')) {
        setDialog({ title: 'Cannot Edit', message: 'Stop the task before editing.', confirmText: 'OK', onConfirm: () => setDialog(null) });
        return;
      }

      if (formData.taskType === 'test_and_cancel') {
        const skus = formData.allowedSKUs.split(',').map(s => s.trim()).filter(s => s.length > 0);

        // Bulk match-profile-to-account path
        if (modalMode === 'create' && formData.matchProfileToAccount) {
          if (!formData.matchProfileGroupIds || formData.matchProfileGroupIds.length === 0) {
            setDialog({ title: 'Missing Fields', message: 'Select at least one profile group.', confirmText: 'OK', onConfirm: () => setDialog(null) });
            return;
          }
          setShowModal(false);
          const result = await BulkCreateTestAndCancelTasksMatchProfile(
            formData.matchProfileGroupIds,
            skus,
            formData.proxyGroupId || '',
            selectedGroup || '',
            formData.stopAfterSuccess || false,
          );
          const created = result?.created || 0;
          const skipped = result?.skipped || [];
          let msg = `Created ${created} task${created === 1 ? '' : 's'}.`;
          if (skipped.length > 0) {
            const lines = skipped.slice(0, 15).map(s => `• ${s.profileName || '(unnamed)'}${s.email ? ` (${s.email})` : ''} — ${s.reason}`);
            msg += `\n\nSkipped ${skipped.length}:\n${lines.join('\n')}`;
            if (skipped.length > 15) msg += `\n…and ${skipped.length - 15} more`;
          }
          setDialog({ title: 'Bulk Create Complete', message: msg, confirmText: 'OK', onConfirm: () => setDialog(null) });
          return;
        }

        if (!formData.accountId || !formData.profileId) {
          setDialog({ title: 'Missing Fields', message: 'Please select both an account and a profile.', confirmText: 'OK', onConfirm: () => setDialog(null) });
          return;
        }
        if (modalMode === 'create') {
          const newTaskId = await CreateTestAndCancelTask(formData.accountId, formData.profileId, skus, formData.proxyGroupId || '');
          if (selectedGroup && newTaskId) {
            try { await AddTaskToGroup(selectedGroup, newTaskId); } catch (e) { console.error('Failed to add task to group:', e); }
          }
        } else if (modalMode === 'edit') {
          await UpdateTask(editingTask.id, formData.accountId, formData.profileId, skus, 1, 0, formData.stopAfterSuccess || false, false, formData.proxyGroupId || '', false, formData.rateLimitRetryPerProxy, formData.rateLimitProxySwitches, formData.rateLimitProxyGroupId || '', formData.shapeBlockMaxRetries, false, '');
          if (editingTask.task_type !== 'test_and_cancel') {
            await SetTaskType(editingTask.id, 'test_and_cancel');
          }
        }
      } else if (formData.taskType === 'checkout') {
        // Checkout task logic
        const skus = formData.allowedSKUs
          .split(',')
          .map(s => s.trim())
          .filter(s => s.length > 0);

        const quantity = parseInt(formData.quantity) || 1;
        const maxCheckoutAttempts = parseInt(formData.maxCheckoutAttempts) || 0;
        const stopAfterSuccess = formData.stopAfterSuccess || false;
        const fastMode = formData.fastMode || false;

        // Match-profile-to-account bulk creation path
        if (modalMode === 'create' && formData.matchProfileToAccount) {
          if (!formData.matchProfileGroupIds || formData.matchProfileGroupIds.length === 0) {
            setDialog({ title: 'Missing Fields', message: 'Select at least one profile group.', confirmText: 'OK', onConfirm: () => setDialog(null) });
            return;
          }
          setShowModal(false);
          const result = await BulkCreateTasksMatchProfile(
            formData.matchProfileGroupIds,
            skus,
            quantity,
            maxCheckoutAttempts,
            stopAfterSuccess,
            fastMode,
            formData.proxyGroupId || '',
            selectedGroup || '',
            formData.rateLimitRetryPerProxy,
            formData.rateLimitProxySwitches,
            formData.rateLimitProxyGroupId || '',
            formData.shapeBlockMaxRetries
          );
          // Show summary dialog with created count + any skipped profiles
          const created = result?.created || 0;
          const skipped = result?.skipped || [];
          let msg = `Created ${created} task${created === 1 ? '' : 's'}.`;
          if (skipped.length > 0) {
            const lines = skipped.slice(0, 15).map(s => `• ${s.profileName || '(unnamed)'}${s.email ? ` (${s.email})` : ''} — ${s.reason}`);
            msg += `\n\nSkipped ${skipped.length}:\n${lines.join('\n')}`;
            if (skipped.length > 15) msg += `\n…and ${skipped.length - 15} more`;
          }
          setDialog({ title: 'Bulk Create Complete', message: msg, confirmText: 'OK', onConfirm: () => setDialog(null) });
          return;
        }

        if (!formData.accountId || !formData.profileId) {
          setDialog({ title: 'Missing Fields', message: 'Please select both an account and a profile.', confirmText: 'OK', onConfirm: () => setDialog(null) });
          return;
        }

        const rlRetry = formData.rateLimitRetryPerProxy;
        const rlSwitches = formData.rateLimitProxySwitches;
        const rlProxyGroup = formData.rateLimitProxyGroupId || '';
        const shapeBlockMaxRetries = formData.shapeBlockMaxRetries;

        const changeAddr = formData.changeAddressOnSubmit || false;
        const masterAddrId = changeAddr ? (formData.masterAddressProfileId || '') : '';

        if (modalMode === 'create') {
          const newTaskId = await CreateTask(formData.accountId, formData.profileId, skus, quantity, maxCheckoutAttempts, stopAfterSuccess, fastMode, formData.proxyGroupId || '', formData.stopOnATC || false, rlRetry, rlSwitches, rlProxyGroup, shapeBlockMaxRetries, changeAddr, masterAddrId);
          // Add to the currently-viewed task group so new tasks don't only appear in "All Tasks".
          if (selectedGroup && newTaskId) {
            try { await AddTaskToGroup(selectedGroup, newTaskId); } catch (e) { console.error('Failed to add task to group:', e); }
          }
        } else if (modalMode === 'edit') {
          // Check if task type changed (monitor → checkout)
          if (editingTask.task_type === 'monitor') {
            // Converting monitor to checkout - delete old and create new
            await DeleteTask(editingTask.id);
            const newTaskId = await CreateTask(formData.accountId, formData.profileId, skus, quantity, maxCheckoutAttempts, stopAfterSuccess, fastMode, formData.proxyGroupId || '', formData.stopOnATC || false, rlRetry, rlSwitches, rlProxyGroup, shapeBlockMaxRetries, changeAddr, masterAddrId);
            if (selectedGroup && newTaskId) {
              try { await AddTaskToGroup(selectedGroup, newTaskId); } catch (e) { console.error('Failed to add task to group:', e); }
            }
          } else {
            // Normal checkout task edit (also handles test_and_cancel → checkout switch)
            await UpdateTask(editingTask.id, formData.accountId, formData.profileId, skus, quantity, maxCheckoutAttempts, stopAfterSuccess, fastMode, formData.proxyGroupId || '', formData.stopOnATC || false, rlRetry, rlSwitches, rlProxyGroup, shapeBlockMaxRetries, changeAddr, masterAddrId);
            if (editingTask.task_type !== 'checkout') {
              await SetTaskType(editingTask.id, 'checkout');
            }
          }
        }
      } else if (formData.taskType === 'monitor') {
        // Monitor task logic
        const config = { monitor_mode: formData.monitorMode };

        if (formData.monitorMode === 'local') {
          if (!formData.monitorSKUs.trim()) {
            setDialog({ title: 'Missing Fields', message: 'Please enter at least one SKU to monitor.', confirmText: 'OK', onConfirm: () => setDialog(null) });
            return;
          }
          if (!formData.proxyGroupId) {
            setDialog({ title: 'Missing Fields', message: 'Please select a proxy group for local monitoring.', confirmText: 'OK', onConfirm: () => setDialog(null) });
            return;
          }

          const skus = formData.monitorSKUs.split(',').map(s => s.trim()).filter(s => s.length > 0);
          config.skus = skus;
          config.proxy_group_id = formData.proxyGroupId;
          config.monitor_delay = parseInt(formData.monitorDelay) || 2000;
        }

        if (modalMode === 'create') {
          const qty = Math.max(1, parseInt(formData.monitorQty) || 1);
          setShowModal(false);
          const newTaskIds = await Promise.all(Array.from({ length: qty }, () => CreateMonitorTask(config)));
          if (selectedGroup) {
            await Promise.all(newTaskIds.filter(Boolean).map(id => AddTaskToGroup(selectedGroup, id).catch(e => console.error('Failed to add monitor task to group:', e))));
          }
        } else if (modalMode === 'edit') {
          if (editingTask.task_type === 'checkout') {
            await DeleteTask(editingTask.id);
            const newTaskId = await CreateMonitorTask(config);
            if (selectedGroup && newTaskId) {
              try { await AddTaskToGroup(selectedGroup, newTaskId); } catch (e) { console.error('Failed to add monitor task to group:', e); }
            }
          } else {
            await DeleteTask(editingTask.id);
            const newTaskId = await CreateMonitorTask(config);
            if (selectedGroup && newTaskId) {
              try { await AddTaskToGroup(selectedGroup, newTaskId); } catch (e) { console.error('Failed to add monitor task to group:', e); }
            }
          }
        }
      }

      setShowModal(false);
      loadTasks();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to save task: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleStart = async (taskId) => {
    try {
      await StartTask(taskId);
      await loadTasks();
    } catch (err) {
      const msg = String(err || '');
      // Backend returns: "account is not logged in (status: logged_out). Please log in via Accounts tab"
      if (/not logged in/i.test(msg)) {
        setDialog({
          title: 'Account not logged in',
          message: "This task's account needs to log in before it can run. Open the Accounts tab and use the Request OTP or Password login button for this account.",
          confirmText: 'OK',
          onConfirm: () => setDialog(null),
        });
        return;
      }
      setDialog({ title: 'Error', message: `Failed to start task: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleStop = async (taskId) => {
    try {
      await StopTask(taskId);
      await loadTasks();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to stop task: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleSelectAll = () => {
    if (selectedTasks.length === filteredTasks.length && filteredTasks.length > 0) {
      setSelectedTasks([]);
      setLastSelectedIndex(null);
    } else {
      setSelectedTasks(filteredTasks.map(t => t.id));
      setLastSelectedIndex(filteredTasks.length - 1);
    }
  };

  const handleStartAll = () => {
    const stopped = new Set(['stopped', 'atc_success', 'atc_failed']);
    Promise.all(filteredTasks.filter(t => stopped.has(t.status)).map(t => StartTask(t.id).catch(console.error)));
  };

  const handleStopAll = () => {
    const stopped = new Set(['stopped', 'atc_success', 'atc_failed']);
    Promise.all(filteredTasks.filter(t => !stopped.has(t.status)).map(t => StopTask(t.id).catch(console.error)));
  };

  const handleRestartAll = async () => {
    await Promise.all(filteredTasks.map(t => RestartTask(t.id).catch(console.error)));
    loadTasks();
  };

  const handleEditAll = () => {
    const allSelected = filteredTasks.map(t => t.id);
    setSelectedTasks(allSelected);
    const types = [...new Set(filteredTasks.map(t => t.task_type || 'checkout'))];
    setBulkEditTaskType(types.length === 1 ? types[0] : '');
    setShowBulkEditModal(true);
  };

  const handleDelete = (taskId) => {
    const task = tasks.find(t => t.id === taskId);
    const accountEmail = task ? getAccountEmail(task.accountId) : 'Unknown';

    setDialog({
      title: 'Delete Task',
      message: `Permanently delete the task for "${accountEmail}"? This cannot be undone.`,
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteTask(taskId);
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete task: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleViewLogs = async (task) => {
    setSelectedTaskForLogs(task);
    try {
      const logs = await GetTaskLogs(task.id);
      setCurrentTaskLogs(logs || []);
      setShowLogModal(true);
    } catch (err) {
      console.error('Failed to load logs:', err);
      setCurrentTaskLogs([]);
      setShowLogModal(true);
    }
  };

  const handleLogScroll = (e) => {
    const { scrollTop, scrollHeight, clientHeight } = e.target;
    const isAtBottom = Math.abs(scrollHeight - clientHeight - scrollTop) < 50;
    setAutoScroll(isAtBottom);
  };

  const handleTaskClick = (task, index, event) => {
    if (event.ctrlKey || event.metaKey) {
      // Toggle single task
      setSelectedTasks(prev =>
        prev.includes(task.id) ? prev.filter(id => id !== task.id) : [...prev, task.id]
      );
      setLastSelectedIndex(index);
    } else if (event.shiftKey && lastSelectedIndex !== null) {
      // Select range
      const start = Math.min(lastSelectedIndex, index);
      const end = Math.max(lastSelectedIndex, index);
      const rangeIds = tasks.slice(start, end + 1).map(t => t.id);
      setSelectedTasks(prev => Array.from(new Set([...prev, ...rangeIds])));
    } else {
      // Plain click: toggle if already the only selection, otherwise select just this one
      if (selectedTasks.length === 1 && selectedTasks[0] === task.id) {
        setSelectedTasks([]);
        setLastSelectedIndex(null);
      } else {
        setSelectedTasks([task.id]);
        setLastSelectedIndex(index);
      }
    }
  };

  const handleClearSelection = () => {
    setSelectedTasks([]);
    setLastSelectedIndex(null);
  };

  const handleMoveToGroup = async (targetGroupId) => {
    try {
      setShowMoveDropdown(false);
      await BulkMoveTasksToGroup(targetGroupId || '', selectedTasks);
      setSelectedTasks([]);
      loadGroups();
      loadTasks();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to move tasks: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleInputChange = (e) => {
    setFormData({
      ...formData,
      [e.target.name]: e.target.value
    });
  };

  const getAccountEmail = (accountId) => {
    const account = accounts.find(a => a.id === accountId);
    return account?.email || 'Unknown';
  };

  const getProfileName = (profileId) => {
    const profile = profiles.find(p => p.id === profileId);
    return profile?.name || 'Unknown';
  };

  const handleCreateGroup = async () => {
    if (!newGroupName.trim()) {
      setDialog({ title: 'Missing Name', message: 'Please enter a group name.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    try {
      await CreateTaskGroup(newGroupName);
      setShowGroupModal(false);
      setNewGroupName('');
      loadGroups();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to create group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleDeleteGroup = (groupID) => {
    const group = groups.find(g => g.id === groupID);
    setDialog({
      title: 'Delete Group',
      message: `Delete "${group?.name || 'this group'}"? Tasks will not be deleted, only the group.`,
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteTaskGroup(groupID);
          if (selectedGroup === groupID) setSelectedGroup(null);
          loadGroups();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete group: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  // Get all task IDs that belong to any group
  const allGroupedTaskIds = new Set(groups.flatMap(g => g.task_ids || []));

  // Ungrouped = tasks not in any group
  const ungroupedTasks = tasks.filter(t => !allGroupedTaskIds.has(t.id));

  // Filter tasks by selected group
  // "All Tasks" (null) shows ungrouped tasks when groups exist, or all tasks when no groups
  const filteredTasks = selectedGroup
    ? tasks.filter(t => {
        const group = groups.find(g => g.id === selectedGroup);
        return group?.task_ids?.includes(t.id);
      })
    : groups.length > 0 ? ungroupedTasks : tasks;

  const getStatusBadge = (status, statusText) => {
    // Monitor tasks encode color in statusText as "colorKey|display text"
    let colorKey = null;
    let displayText = null;
    if (statusText && statusText.includes('|')) {
      const sep = statusText.indexOf('|');
      colorKey = statusText.slice(0, sep);
      displayText = statusText.slice(sep + 1);
    }

    const monitorVariants = {
      amber: { bg: 'bg-amber-500/10', color: 'text-amber-400', border: 'border-amber-500/20', pulse: true,  dot: 'bg-amber-400' },
      green: { bg: 'bg-emerald-500/10', color: 'text-emerald-400', border: 'border-emerald-500/20', pulse: true,  dot: 'bg-emerald-400' },
      red:   { bg: 'bg-orange-500/10', color: 'text-orange-400', border: 'border-orange-500/20', pulse: false, dot: '' },
      gray:  { bg: 'bg-gray-400/10',   color: 'text-gray-400',   border: 'border-gray-400/20',   pulse: false, dot: '' },
    };

    if (colorKey && monitorVariants[colorKey]) {
      const v = monitorVariants[colorKey];
      return (
        <span className={`inline-flex items-start gap-1.5 px-2 py-1 rounded text-[0.6875rem] font-medium max-w-full ${v.bg} ${v.color} border ${v.border}`}>
          {v.pulse && <span className={`mt-[3px] w-1.5 h-1.5 rounded-full ${v.dot} animate-pulse shrink-0`} />}
          <span className="break-words">{displayText}</span>
        </span>
      );
    }

    const badges = {
      'stopped':     { bg: 'bg-gray-400/10',    text: 'Stopped',     color: 'text-gray-400',    border: 'border-gray-400/20',    pulse: false },
      'waiting':     { bg: 'bg-amber-400/10',   text: 'Waiting',     color: 'text-amber-400',   border: 'border-amber-400/20',   pulse: false },
      'running':     { bg: 'bg-emerald-400/10', text: 'Running',     color: 'text-emerald-400', border: 'border-emerald-400/20', pulse: true  },
      'atc_success': { bg: 'bg-emerald-400/10', text: 'ATC Success', color: 'text-emerald-400', border: 'border-emerald-400/20', pulse: false },
      'atc_failed':  { bg: 'bg-red-400/10',     text: 'ATC Failed',  color: 'text-red-400',     border: 'border-red-400/20',     pulse: false },
    };
    const badge = badges[status] || badges['stopped'];
    const label = statusText || badge.text;
    return (
      <span className={`inline-flex items-start gap-1.5 px-2 py-1 rounded text-[0.6875rem] font-medium max-w-full ${badge.bg} ${badge.color} border ${badge.border}`}>
        {badge.pulse && <span className="mt-[3px] w-1.5 h-1.5 rounded-full bg-emerald-400 animate-pulse shrink-0" />}
        <span className="break-words">{label}</span>
      </span>
    );
  };

  const getTaskTypeBadge = (taskType) => {
    const label = taskType === 'monitor' ? 'Monitor' : taskType === 'test_and_cancel' ? 'Test & Cancel' : 'Checkout';
    return (
      <span className="inline-flex items-center px-2 py-0.5 rounded text-[0.6875rem] font-medium text-eclipse-text-secondary bg-eclipse-bg-card border border-eclipse-border">
        {label}
      </span>
    );
  };

  const runningCount = filteredTasks.filter(t => t.status === 'running' || t.status === 'waiting').length;

  // Collect all currently in-stock (tcin + productInfo) pairs across running monitor tasks.
  // Deduplicate by TCIN so multiple monitors watching the same SKU don't repeat entries.
  const inStockItems = useMemo(() => {
    const seen = new Set();
    const items = [];
    tasks.forEach(task => {
      if (task.task_type !== 'monitor' || !task.in_stock_tcins?.length) return;
      task.in_stock_tcins.forEach(tcin => {
        if (seen.has(tcin)) return;
        seen.add(tcin);
        const info = task.monitor_config?.product_infos?.[tcin];
        if (info?.image_url || info?.name) {
          items.push({ tcin, name: info.name || tcin, image_url: info.image_url || '' });
        }
      });
    });
    return items;
  }, [tasks]);

  // Cycle through in-stock images every 2.5s when multiple are in stock
  useEffect(() => {
    if (inStockItems.length <= 1) { setInStockCycleIdx(0); return; }
    const id = setInterval(() => setInStockCycleIdx(i => (i + 1) % inStockItems.length), 2500);
    return () => clearInterval(id);
  }, [inStockItems.length]);

  const cycleItem = inStockItems[inStockCycleIdx % Math.max(inStockItems.length, 1)] || null;

  return (
    <div className="h-full flex flex-col bg-eclipse-bg">
      {/* In-stock alert banner */}
      {cycleItem && (
        <div className="mx-4 mt-4 flex items-center gap-3 px-3 py-2.5 rounded-xl bg-emerald-500/10 border border-emerald-500/25">
          {cycleItem.image_url && (
            <img
              src={cycleItem.image_url}
              alt=""
              className="w-10 h-10 rounded-lg object-contain bg-eclipse-bg-card shrink-0"
              onError={(e) => { e.currentTarget.style.display = 'none'; }}
            />
          )}
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-2">
              <span className="w-1.5 h-1.5 rounded-full bg-emerald-400 animate-pulse shrink-0" />
              <span className="text-[0.6875rem] font-semibold text-emerald-400 uppercase tracking-wider">In Stock</span>
              {inStockItems.length > 1 && (
                <span className="text-[0.6875rem] text-emerald-400/60">{inStockCycleIdx + 1} / {inStockItems.length}</span>
              )}
            </div>
            <div className="text-[0.8125rem] text-eclipse-text truncate mt-0.5" title={cycleItem.name}>
              {cycleItem.name}
            </div>
          </div>
          <span className="shrink-0 text-[0.6875rem] text-eclipse-text-dim font-mono">{cycleItem.tcin}</span>
        </div>
      )}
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
              {(groups.length === 0 || ungroupedTasks.length > 0) && (
                <button
                  onClick={() => setSelectedGroup(null)}
                  className={`w-full px-3 py-2 text-left transition-colors ${
                    !selectedGroup
                      ? 'bg-eclipse-purple/10'
                      : 'hover:bg-eclipse-bg-card'
                  }`}
                >
                  <div className="flex items-center justify-between">
                    <span className="text-[0.8125rem] font-medium text-eclipse-text">
                      {groups.length > 0 ? 'Ungrouped' : 'All Tasks'}
                    </span>
                    <span className="text-[0.6875rem] text-eclipse-text-dim">
                      {groups.length > 0 ? ungroupedTasks.length : tasks.length}
                    </span>
                  </div>
                  {(() => {
                    const count = groups.length > 0
                      ? ungroupedTasks.filter(t => t.status === 'running' || t.status === 'waiting').length
                      : tasks.filter(t => t.status === 'running' || t.status === 'waiting').length;
                    return count > 0 ? <span className="text-[0.6875rem] text-emerald-400">{count} active</span> : null;
                  })()}
                </button>
              )}

              {groups.map((group) => {
                const groupTasks = tasks.filter(t => group.task_ids?.includes(t.id));
                const groupRunningCount = groupTasks.filter(t => t.status === 'running' || t.status === 'waiting').length;
                return (
                  <button
                    key={group.id}
                    onClick={() => setSelectedGroup(group.id)}
                    className={`w-full px-3 py-2 text-left group transition-colors ${
                      selectedGroup === group.id
                        ? 'bg-eclipse-purple/10'
                        : 'hover:bg-eclipse-bg-card'
                    }`}
                  >
                    <div className="flex items-center justify-between relative">
                      <span className="text-[0.8125rem] font-medium text-eclipse-text">{group.name}</span>
                      <span className="text-[0.6875rem] text-eclipse-text-dim group-hover:opacity-0 transition-opacity">{groupTasks.length}</span>
                      <button
                        onClick={(e) => { e.stopPropagation(); handleDeleteGroup(group.id); }}
                        className="absolute right-0 opacity-0 group-hover:opacity-100 p-0.5 text-red-400 hover:bg-red-500/20 rounded transition-all"
                        title="Delete group"
                      >
                        <Trash2 className="w-3 h-3" />
                      </button>
                    </div>
                    {groupRunningCount > 0 && (
                      <span className="text-[0.6875rem] text-emerald-400">{groupRunningCount} active</span>
                    )}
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
            setSelectedTasks([]);
            setLastSelectedIndex(null);
          }
        }}>
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl overflow-hidden">
          {/* Table Header */}
          <div className="px-4 py-2.5 border-b border-eclipse-border flex items-center justify-between">
            <span className="text-xs text-eclipse-text-dim">
              {filteredTasks.length} total · {runningCount} active
              {selectedTasks.length > 0 && <> · <span className="text-eclipse-purple-light">{selectedTasks.length} selected</span></>}
            </span>
            <div className="flex items-center gap-1.5">
              <button
                onClick={handleStartAll}
                className="flex items-center gap-1 px-2.5 py-1 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg border border-eclipse-border hover:border-eclipse-text-dim rounded-lg transition-colors"
                title="Start all stopped tasks in this group"
              >
                <Play size={10} />
                Start All
              </button>
              <button
                onClick={handleStopAll}
                className="flex items-center gap-1 px-2.5 py-1 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg border border-eclipse-border hover:border-eclipse-text-dim rounded-lg transition-colors"
                title="Stop all running tasks in this group"
              >
                <Square size={10} />
                Stop All
              </button>
              <button
                onClick={handleRestartAll}
                className="flex items-center gap-1 px-2.5 py-1 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg border border-eclipse-border hover:border-eclipse-text-dim rounded-lg transition-colors"
                title="Restart all tasks in this group"
              >
                <RefreshCw size={10} />
                Restart All
              </button>
              <button
                onClick={handleEditAll}
                className="flex items-center gap-1 px-2.5 py-1 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg border border-eclipse-border hover:border-eclipse-text-dim rounded-lg transition-colors"
                title="Bulk edit all tasks in this group"
              >
                <Edit2 size={10} />
                Edit All
              </button>
              <div className="w-px h-4 bg-eclipse-border mx-0.5" />
              <button
                onClick={handleCreate}
                className="flex items-center gap-1.5 px-2.5 py-1 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                <Plus size={12} />
                Create Task
              </button>
            </div>
          </div>
          {filteredTasks.length === 0 ? (
            <div className="text-center py-12 text-eclipse-text-secondary">
              <p className="text-sm mb-1">No tasks in this group</p>
              <p className="text-xs text-eclipse-text-dim">Create a task or add existing tasks to this group</p>
            </div>
          ) : (
            <table className="w-full table-fixed">
              <thead className="bg-eclipse-bg-elevated sticky top-0">
                <tr>
                  <th className="px-4 py-2 w-10">
                    <div
                      onClick={handleSelectAll}
                      className={`w-3.5 h-3.5 rounded border cursor-pointer flex items-center justify-center transition-colors ${
                        selectedTasks.length === filteredTasks.length && filteredTasks.length > 0
                          ? 'bg-eclipse-purple border-eclipse-purple'
                          : selectedTasks.length > 0
                            ? 'border-eclipse-purple/60 bg-eclipse-purple/20'
                            : 'border-eclipse-border hover:border-eclipse-purple/50'
                      }`}
                    >
                      {selectedTasks.length === filteredTasks.length && filteredTasks.length > 0
                        ? <Check size={9} className="text-white" />
                        : selectedTasks.length > 0
                          ? <div className="w-1.5 h-px bg-eclipse-purple-light rounded" />
                          : null}
                    </div>
                  </th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-24">Type</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-52">Account</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-36">Profile</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-28">Proxy</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-40">Status</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-20">SKUs</th>
                  <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider w-24">Actions</th>
                </tr>
              </thead>
              <tbody>
                {filteredTasks.map((task, index) => (
                  <tr
                    key={task.id}
                    className={`border-t border-eclipse-border transition-colors cursor-pointer select-none h-[60px] ${
                      selectedTasks.includes(task.id)
                        ? 'bg-eclipse-purple/10'
                        : 'hover:bg-eclipse-bg-card'
                    }`}
                    onClick={(e) => {
                      if (e.target.tagName !== 'BUTTON' && !e.target.closest('button')) {
                        handleTaskClick(task, index, e);
                      }
                    }}
                    onContextMenu={(e) => {
                      e.preventDefault();
                      // If right-clicking a non-selected task, select it first
                      if (!selectedTasks.includes(task.id)) {
                        setSelectedTasks([task.id]);
                        setLastSelectedIndex(index);
                      }
                      setShowMoveSubmenu(false);
                      setContextMenu({ x: e.clientX, y: e.clientY });
                    }}
                  >
                    <td className="px-4 py-0 h-[60px] overflow-hidden w-10">
                      <div
                        onClick={(e) => {
                          e.stopPropagation();
                          if (selectedTasks.includes(task.id)) {
                            setSelectedTasks(prev => prev.filter(id => id !== task.id));
                          } else {
                            setSelectedTasks(prev => [...prev, task.id]);
                            setLastSelectedIndex(index);
                          }
                        }}
                        className={`w-3.5 h-3.5 rounded border cursor-pointer flex items-center justify-center transition-colors ${
                          selectedTasks.includes(task.id)
                            ? 'bg-eclipse-purple border-eclipse-purple'
                            : 'border-eclipse-border hover:border-eclipse-purple/50'
                        }`}
                      >
                        {selectedTasks.includes(task.id) && <Check size={9} className="text-white" />}
                      </div>
                    </td>
                    <td className="px-4 py-0 h-[60px] overflow-hidden">
                      {getTaskTypeBadge(task.task_type || 'checkout')}
                    </td>
                    <td className="px-4 py-0 h-[60px] text-[0.8125rem] text-eclipse-text overflow-hidden">
                      {task.task_type === 'monitor' ? (() => {
                        const skus = task.monitor_config?.skus || [];
                        const firstTCIN = skus[0];
                        const info = task.monitor_config?.product_infos?.[firstTCIN];
                        const extra = skus.length - 1;
                        if (info?.name || info?.image_url) {
                          return (
                            <div className="flex items-center gap-2 min-w-0">
                              {info.image_url && (
                                <img
                                  src={info.image_url}
                                  alt=""
                                  className="w-7 h-7 rounded object-contain bg-eclipse-bg-card shrink-0"
                                  onError={(e) => { e.currentTarget.style.display = 'none'; }}
                                />
                              )}
                              <div className="min-w-0">
                                <div className="text-[0.75rem] text-eclipse-text truncate max-w-[160px]" title={info.name}>
                                  {info.name || firstTCIN}
                                </div>
                                <div className="text-[0.625rem] text-eclipse-text-dim font-mono">{firstTCIN}</div>
                              </div>
                              {extra > 0 && (
                                <span className="shrink-0 text-[0.6875rem] text-eclipse-text-dim bg-eclipse-bg-card border border-eclipse-border rounded px-1">
                                  +{extra}
                                </span>
                              )}
                            </div>
                          );
                        }
                        if (firstTCIN) {
                          return (
                            <div className="flex items-center gap-1.5">
                              <span className="text-[0.75rem] text-eclipse-text-secondary font-mono">{firstTCIN}</span>
                              {extra > 0 && (
                                <span className="text-[0.6875rem] text-eclipse-text-dim bg-eclipse-bg-card border border-eclipse-border rounded px-1">+{extra}</span>
                              )}
                            </div>
                          );
                        }
                        return <span className="text-eclipse-text-dim">—</span>;
                      })() : (
                        <span className="truncate block">{getAccountEmail(task.account_id)}</span>
                      )}
                    </td>
                    <td className="px-4 py-0 h-[60px] text-[0.8125rem] text-eclipse-text-secondary overflow-hidden">
                      {task.task_type === 'monitor' ? (
                        <span className="text-eclipse-text-dim">—</span>
                      ) : (
                        <span className="truncate block">{getProfileName(task.profile_id)}</span>
                      )}
                    </td>
                    <td className="px-4 py-0 h-[60px] text-[0.8125rem] overflow-hidden">
                      {(() => {
                        const pgId = task.task_type === 'monitor'
                          ? task.monitor_config?.proxy_group_id
                          : task.proxy_group_id;
                        if (pgId) {
                          return (
                            <span className="truncate block text-eclipse-text-secondary">
                              {proxyGroups.find(g => g.id === pgId)?.name || 'Unknown group'}
                            </span>
                          );
                        }
                        return <span className="text-eclipse-text-dim font-mono text-[0.6875rem]">localhost</span>;
                      })()}
                    </td>
                    <td className="px-4 py-0 h-[60px] overflow-hidden">
                      {getStatusBadge(task.status, task.status_text)}
                    </td>
                    <td className="px-4 py-0 h-[60px] text-[0.8125rem] text-eclipse-text-secondary overflow-hidden">
                      {task.task_type === 'monitor' && task.monitor_config ? (
                        <>
                          {task.monitor_config.skus?.length || 0}
                          <span className="ml-1.5 text-[0.6875rem] text-eclipse-text-dim">
                            ({task.monitor_config.mode})
                          </span>
                        </>
                      ) : (
                        <>{task.allowed_skus ? task.allowed_skus.length : 0}</>
                      )}
                    </td>
                    <td className="px-4 py-0 h-[60px] overflow-hidden">
                      <div className="flex gap-0.5">
                        {(task.status === 'stopped' || task.status === 'atc_success' || task.status === 'atc_failed') ? (
                          <button
                            onClick={() => handleStart(task.id)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                            title="Start Task"
                          >
                            <Play size={13} />
                          </button>
                        ) : (
                          <button
                            onClick={() => handleStop(task.id)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                            title="Stop Task"
                          >
                            <Square size={13} />
                          </button>
                        )}
                        {(() => {
                          const canEdit = task.status === 'stopped' || task.status === 'atc_success' || task.status === 'atc_failed';
                          return (
                            <button
                              onClick={() => handleEdit(task)}
                              disabled={!canEdit}
                              className={`p-1.5 rounded transition-colors ${
                                !canEdit
                                  ? 'text-eclipse-border cursor-not-allowed'
                                  : 'text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card'
                              }`}
                              title={!canEdit ? 'Stop task to edit' : 'Edit Task'}
                            >
                              <Edit2 size={13} />
                            </button>
                          );
                        })()}
                        <button
                          onClick={() => handleDelete(task.id)}
                          className="p-1.5 text-eclipse-text-dim hover:text-red-400 hover:bg-red-500/10 rounded transition-colors"
                          title="Delete"
                        >
                          <Trash2 size={13} />
                        </button>
                        <button
                          onClick={() => handleViewLogs(task)}
                          className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                          title="View Logs"
                        >
                          <FileText size={13} />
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
        <div
          className="fixed z-50"
          style={{ left: contextMenu.x, top: contextMenu.y }}
        >
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg py-1 min-w-[150px]"
            onClick={() => setContextMenu(null)}
          >
            <button
              onClick={async () => {
                // Parallel fire-and-forget: each StartTask runs concurrently on its own
                // backend goroutine. No shared state across tasks (different accounts,
                // different proxies, different files), so they can all validate profile +
                // refresh tokens in parallel instead of one-by-one.
                await Promise.all(
                  selectedTasks.map(taskId =>
                    StartTask(taskId).catch(err => console.error(`StartTask ${taskId} failed:`, err))
                  )
                );
                loadTasks(); setSelectedTasks([]);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Start{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            <button
              onClick={async () => {
                // Parallel: each StopTask cancels its own task's context and waits for
                // that task's goroutine to exit (can take a few seconds if the worker is
                // mid-HTTP-call). Running them concurrently means the total wall clock is
                // roughly the slowest single task instead of the sum of all of them.
                await Promise.all(
                  selectedTasks.map(taskId =>
                    StopTask(taskId).catch(err => console.error(`StopTask ${taskId} failed:`, err))
                  )
                );
                loadTasks(); setSelectedTasks([]);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Stop{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            <button
              onClick={async () => {
                // Each RestartTask stops then starts the task atomically in the backend.
                // Parallel across selected tasks — they're independent, so wall-clock is
                // the slowest single restart rather than the sum.
                await Promise.all(
                  selectedTasks.map(taskId =>
                    RestartTask(taskId).catch(err => console.error(`RestartTask ${taskId} failed:`, err))
                  )
                );
                loadTasks(); setSelectedTasks([]);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Restart{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            <button
              onClick={(e) => {
                e.stopPropagation();
                if (selectedTasks.length === 1) {
                  const task = tasks.find(t => t.id === selectedTasks[0]);
                  if (task && (task.status === 'stopped' || task.status === 'atc_success' || task.status === 'atc_failed')) {
                    handleEdit(task);
                    setContextMenu(null);
                  }
                } else {
                  const selTypes = [...new Set(selectedTasks.map(id => {
                    const tk = tasks.find(t => t.id === id);
                    return tk?.task_type || 'checkout';
                  }))];
                  setBulkEditTaskType(selTypes.length === 1 ? selTypes[0] : '');
                  setShowBulkEditModal(true);
                  setContextMenu(null);
                }
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Edit{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            {groups.length > 0 && (
              <div
                className="relative"
                onMouseEnter={() => setShowMoveSubmenu(true)}
                onMouseLeave={() => setShowMoveSubmenu(false)}
              >
                <button
                  className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors flex items-center justify-between"
                  onClick={(e) => { e.stopPropagation(); setShowMoveSubmenu(!showMoveSubmenu); }}
                >
                  Move to...
                  <span className="text-eclipse-text-dim text-[0.65rem]">›</span>
                </button>
                {showMoveSubmenu && (
                  <div className="absolute left-full top-0 ml-0.5 bg-eclipse-bg-elevated border border-eclipse-border rounded-xl shadow-lg py-1 min-w-[130px]">
                    <button
                      onClick={() => { handleMoveToGroup(null); setContextMenu(null); }}
                      className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
                    >
                      Ungrouped
                    </button>
                    {groups.map(g => (
                      <button
                        key={g.id}
                        onClick={() => { handleMoveToGroup(g.id); setContextMenu(null); }}
                        className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
                      >
                        {g.name}
                      </button>
                    ))}
                  </div>
                )}
              </div>
            )}
            {selectedTasks.length === 1 && (
              <button
                onClick={() => handleViewLogs(tasks.find(t => t.id === selectedTasks[0]))}
                className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
              >
                View Logs
              </button>
            )}
            <button
              onClick={(e) => {
                e.stopPropagation();
                const ids = [...selectedTasks];
                setBulkProxyTargets(ids);
                // Seed with the first selected task's current proxy group
                const first = tasks.find(t => t.id === ids[0]);
                setBulkProxyValue(first?.proxy_group_id || '');
                setContextMenu(null);
                setShowBulkProxyModal(true);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Set Proxy Group{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            <button
              onClick={async () => {
                setContextMenu(null);
                await Promise.all(
                  selectedTasks.map(taskId =>
                    ClearTaskData(taskId).catch(err => console.error(`ClearTaskData ${taskId} failed:`, err))
                  )
                );
                loadTasks();
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Clear task data{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                const count = selectedTasks.length;
                setContextMenu(null);
                setDialog({
                  title: 'Delete Tasks',
                  message: `Delete ${count} task${count > 1 ? 's' : ''}? This cannot be undone.`,
                  confirmText: 'Delete',
                  variant: 'destructive',
                  onConfirm: async () => {
                    setDialog(null);
                    await Promise.all(selectedTasks.map(taskId => DeleteTask(taskId)));
                    loadTasks(); setSelectedTasks([]);
                  }
                });
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-red-400/80 hover:text-red-400 hover:bg-red-500/10 transition-colors"
            >
              Delete{selectedTasks.length > 1 ? ` (${selectedTasks.length})` : ''}
            </button>
          </div>
        </div>
      )}

      {/* Click-away listener for context menu */}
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
                {modalMode === 'create' ? 'Create Task' : 'Edit Task'}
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
              {/* Task Type Dropdown (Shown in both Create and Edit modes) */}
              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Task Type
                </label>
                <Select
                  name="taskType"
                  value={formData.taskType}
                  onChange={handleInputChange}
                  options={[
                    { value: 'checkout', label: 'Checkout Task' },
                    { value: 'test_and_cancel', label: 'Test & Cancel' },
                    { value: 'monitor', label: 'Monitor Task' },
                  ]}
                />
                <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                  {formData.taskType === 'checkout'
                    ? 'Automated checkout when items are in stock'
                    : formData.taskType === 'test_and_cancel'
                    ? 'Places order then immediately cancels — verifies full checkout flow'
                    : 'Monitor product availability'}
                  {modalMode === 'edit' && ' · Switching type will recreate the task'}
                </p>
              </div>

              {/* Conditional Fields Based on Task Type */}
              {formData.taskType === 'test_and_cancel' ? (
                <>
                  {/* Match profile to account — bulk create (only on create) */}
                  {modalMode === 'create' && (
                    <label className="flex items-start gap-2 p-2.5 bg-eclipse-bg rounded-lg border border-eclipse-border cursor-pointer hover:border-eclipse-purple/40 transition-colors">
                      <input
                        type="checkbox"
                        name="matchProfileToAccount"
                        checked={formData.matchProfileToAccount}
                        onChange={(e) => setFormData({ ...formData, matchProfileToAccount: e.target.checked })}
                        className="mt-0.5 w-3.5 h-3.5 shrink-0 accent-eclipse-purple"
                      />
                      <div className="flex-1 min-w-0">
                        <div className="text-xs font-medium text-eclipse-text">Match profile to account</div>
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                          Pick one or more profile groups. One task per profile is created, pairing each with the account whose email matches the profile.
                        </p>
                      </div>
                    </label>
                  )}

                  {formData.matchProfileToAccount && modalMode === 'create' ? (
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Profile Source</label>
                      <div className="max-h-40 overflow-y-auto bg-eclipse-bg border border-eclipse-border rounded-lg divide-y divide-eclipse-border">
                        {(() => {
                          const allChecked = formData.matchProfileGroupIds.includes('__all__');
                          return (
                            <label className="flex items-center gap-2 px-3 py-2 cursor-pointer hover:bg-eclipse-bg-card transition-colors">
                              <input
                                type="checkbox"
                                checked={allChecked}
                                onChange={(e) => {
                                  setFormData({ ...formData, matchProfileGroupIds: e.target.checked ? ['__all__'] : [] });
                                }}
                                className="w-3.5 h-3.5 accent-eclipse-purple"
                              />
                              <span className="text-[0.8125rem] text-eclipse-text flex-1 min-w-0 truncate font-medium">All Profiles</span>
                              <span className="text-[0.6875rem] text-eclipse-text-dim shrink-0">{profiles.length}</span>
                            </label>
                          );
                        })()}
                        {profileGroups.map(pg => {
                          const allChecked = formData.matchProfileGroupIds.includes('__all__');
                          const checked = formData.matchProfileGroupIds.includes(pg.id);
                          return (
                            <label
                              key={pg.id}
                              className={`flex items-center gap-2 px-3 py-2 transition-colors ${allChecked ? 'opacity-40 cursor-not-allowed' : 'cursor-pointer hover:bg-eclipse-bg-card'}`}
                            >
                              <input
                                type="checkbox"
                                checked={checked && !allChecked}
                                disabled={allChecked}
                                onChange={(e) => {
                                  const ids = new Set(formData.matchProfileGroupIds.filter(id => id !== '__all__'));
                                  if (e.target.checked) ids.add(pg.id); else ids.delete(pg.id);
                                  setFormData({ ...formData, matchProfileGroupIds: Array.from(ids) });
                                }}
                                className="w-3.5 h-3.5 accent-eclipse-purple"
                              />
                              <span className="text-[0.8125rem] text-eclipse-text flex-1 min-w-0 truncate">{pg.name}</span>
                              <span className="text-[0.6875rem] text-eclipse-text-dim shrink-0">{(pg.profile_ids || []).length}</span>
                            </label>
                          );
                        })}
                      </div>
                    </div>
                  ) : (
                    <>
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Account</label>
                        <Select
                          name="accountId"
                          value={formData.accountId}
                          onChange={handleInputChange}
                          placeholder="Select an account"
                          options={accounts.map(acc => ({ value: acc.id, label: acc.email }))}
                        />
                      </div>
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Profile</label>
                        <Select
                          name="profileId"
                          value={formData.profileId}
                          onChange={handleInputChange}
                          placeholder="Select a profile"
                          options={profiles.map(prof => ({ value: prof.id, label: prof.name }))}
                        />
                      </div>
                    </>
                  )}

                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Proxy Group</label>
                    <Select
                      name="proxyGroupId"
                      value={formData.proxyGroupId}
                      onChange={handleInputChange}
                      options={[
                        { value: '', label: 'localhost (direct)' },
                        ...proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` })),
                      ]}
                    />
                  </div>
                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Allowed SKUs (TCINs)</label>
                    <textarea
                      name="allowedSKUs"
                      value={formData.allowedSKUs}
                      onChange={handleInputChange}
                      className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                      placeholder="Enter TCINs, comma-separated: 90085930, ..."
                      rows="2"
                    />
                  </div>
                  <div className="p-2.5 bg-eclipse-bg rounded-lg border border-eclipse-border text-[0.6875rem] text-eclipse-text-dim">
                    Quantity is always 1. Places a real order then immediately cancels it — use this to verify the full checkout flow without keeping the order.
                  </div>
                  <div className="space-y-2">
                    <label className="flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={formData.stopAfterSuccess}
                        onChange={(e) => setFormData({...formData, stopAfterSuccess: e.target.checked})}
                        className="rounded"
                      />
                      <span className="text-xs text-eclipse-text">Stop after first successful cancel</span>
                    </label>
                  </div>
                </>
              ) : formData.taskType === 'checkout' ? (
                <>
                  {/* Match profile to account — bulk create mode (only on create) */}
                  {modalMode === 'create' && (
                    <label className="flex items-start gap-2 p-2.5 bg-eclipse-bg rounded-lg border border-eclipse-border cursor-pointer hover:border-eclipse-purple/40 transition-colors">
                      <input
                        type="checkbox"
                        name="matchProfileToAccount"
                        checked={formData.matchProfileToAccount}
                        onChange={(e) => setFormData({ ...formData, matchProfileToAccount: e.target.checked })}
                        className="mt-0.5 w-3.5 h-3.5 shrink-0 accent-eclipse-purple"
                      />
                      <div className="flex-1 min-w-0">
                        <div className="text-xs font-medium text-eclipse-text">Match profile to account</div>
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                          Pick one or more profile groups. One task per profile is created, pairing each with the account whose email matches the profile.
                        </p>
                      </div>
                    </label>
                  )}

                  {/* Checkout Task Fields */}
                  {formData.matchProfileToAccount && modalMode === 'create' ? (
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                        Profile Source
                      </label>
                      <div className="max-h-40 overflow-y-auto bg-eclipse-bg border border-eclipse-border rounded-lg divide-y divide-eclipse-border">
                        {/* All Profiles — virtual entry for users who don't bucket profiles into groups */}
                        {(() => {
                          const allChecked = formData.matchProfileGroupIds.includes('__all__');
                          return (
                            <label className="flex items-center gap-2 px-3 py-2 cursor-pointer hover:bg-eclipse-bg-card transition-colors">
                              <input
                                type="checkbox"
                                checked={allChecked}
                                onChange={(e) => {
                                  if (e.target.checked) {
                                    // Selecting "All Profiles" replaces any group selection.
                                    setFormData({ ...formData, matchProfileGroupIds: ['__all__'] });
                                  } else {
                                    setFormData({ ...formData, matchProfileGroupIds: [] });
                                  }
                                }}
                                className="w-3.5 h-3.5 accent-eclipse-purple"
                              />
                              <span className="text-[0.8125rem] text-eclipse-text flex-1 min-w-0 truncate font-medium">All Profiles</span>
                              <span className="text-[0.6875rem] text-eclipse-text-dim shrink-0">{profiles.length}</span>
                            </label>
                          );
                        })()}
                        {profileGroups.length === 0 ? (
                          <div className="px-3 py-4 text-center text-[0.6875rem] text-eclipse-text-dim">
                            No profile groups — use "All Profiles" above, or create a group on the Profiles tab.
                          </div>
                        ) : profileGroups.map(pg => {
                          const allChecked = formData.matchProfileGroupIds.includes('__all__');
                          const checked = formData.matchProfileGroupIds.includes(pg.id);
                          return (
                            <label
                              key={pg.id}
                              className={`flex items-center gap-2 px-3 py-2 transition-colors ${allChecked ? 'opacity-40 cursor-not-allowed' : 'cursor-pointer hover:bg-eclipse-bg-card'}`}
                            >
                              <input
                                type="checkbox"
                                checked={checked && !allChecked}
                                disabled={allChecked}
                                onChange={(e) => {
                                  // Individual group selection clears the "All Profiles" sentinel.
                                  const ids = new Set(formData.matchProfileGroupIds.filter(id => id !== '__all__'));
                                  if (e.target.checked) ids.add(pg.id);
                                  else ids.delete(pg.id);
                                  setFormData({ ...formData, matchProfileGroupIds: Array.from(ids) });
                                }}
                                className="w-3.5 h-3.5 accent-eclipse-purple"
                              />
                              <span className="text-[0.8125rem] text-eclipse-text flex-1 min-w-0 truncate">{pg.name}</span>
                              <span className="text-[0.6875rem] text-eclipse-text-dim shrink-0">{(pg.profile_ids || []).length}</span>
                            </label>
                          );
                        })}
                      </div>
                      <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                        Profiles without an email, or with no matching account, will be skipped and reported.
                      </p>
                    </div>
                  ) : (
                    <>
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                          Account
                        </label>
                        <Select
                          name="accountId"
                          value={formData.accountId}
                          onChange={handleInputChange}
                          placeholder="Select an account"
                          options={accounts.map(acc => ({ value: acc.id, label: acc.email }))}
                        />
                      </div>

                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                          Profile
                        </label>
                        <Select
                          name="profileId"
                          value={formData.profileId}
                          onChange={handleInputChange}
                          placeholder="Select a profile"
                          options={profiles.map(prof => ({ value: prof.id, label: prof.name }))}
                        />
                      </div>
                    </>
                  )}

                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                      Proxy Group
                    </label>
                    <Select
                      name="proxyGroupId"
                      value={formData.proxyGroupId}
                      onChange={handleInputChange}
                      options={[
                        { value: '', label: 'localhost (direct)' },
                        ...proxyGroups.map(g => ({
                          value: g.id,
                          label: `${g.name} (${g.proxies?.length || 0} proxies)`,
                        })),
                      ]}
                    />
                    <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                      Task rotates through this group on retries. Leave on localhost to run direct.
                    </p>
                  </div>

                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                      Allowed SKUs (TCINs)
                    </label>
                    <textarea
                      name="allowedSKUs"
                      value={formData.allowedSKUs}
                      onChange={handleInputChange}
                      className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                      placeholder="Enter TCINs, comma-separated: 90085930, 90234523, ..."
                      rows="2"
                    />
                    <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                      Separate multiple SKUs with commas
                    </p>
                  </div>

                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                      Checkout Quantity
                    </label>
                    <input
                      type="number"
                      name="quantity"
                      min="1"
                      max="10"
                      value={formData.quantity}
                      onChange={handleInputChange}
                      className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                      placeholder="1"
                    />
                    <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                      Number of items to add to cart per checkout attempt
                    </p>
                  </div>

                  {/* Checkout Attempt Settings */}
                  <div className="space-y-2.5 mt-2 p-3 bg-eclipse-bg rounded-lg border border-eclipse-border">
                    <h4 className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wider">Checkout Settings</h4>

                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                        Max Checkout Attempts (per SKU)
                      </label>
                      <input
                        type="number"
                        name="maxCheckoutAttempts"
                        min="0"
                        max="20"
                        value={formData.maxCheckoutAttempts}
                        onChange={handleInputChange}
                        className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                      />
                      <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                        0 = unlimited attempts • Cooldown: 5 minutes after last attempt
                      </p>
                    </div>

                    <label className="flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={formData.stopAfterSuccess}
                        onChange={(e) => setFormData({...formData, stopAfterSuccess: e.target.checked})}
                        className="rounded"
                      />
                      <span className="text-xs text-eclipse-text">Stop after successful checkout</span>
                    </label>

                    <label className="flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={formData.fastMode}
                        onChange={(e) => setFormData({...formData, fastMode: e.target.checked})}
                        className="rounded"
                      />
                      <span className="text-xs text-eclipse-text">Fast Mode (Skip CVV)</span>
                    </label>

                    <label className="flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={formData.stopOnATC}
                        onChange={(e) => setFormData({...formData, stopOnATC: e.target.checked})}
                        className="rounded"
                      />
                      <span className="text-xs text-eclipse-text">Stop on ATC</span>
                    </label>

                    <label className="flex items-center gap-2 cursor-pointer">
                      <input
                        type="checkbox"
                        checked={formData.changeAddressOnSubmit}
                        onChange={(e) => setFormData({...formData, changeAddressOnSubmit: e.target.checked, masterAddressProfileId: e.target.checked ? formData.masterAddressProfileId : ''})}
                        className="rounded"
                      />
                      <span className="text-xs text-eclipse-text">Change Address on Submit</span>
                    </label>
                  </div>

                  {/* Master Address dropdown — visible only when Change Address is checked */}
                  {formData.changeAddressOnSubmit && (
                    <div className="mt-2">
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Master Address</label>
                      <Select
                        value={formData.masterAddressProfileId}
                        onChange={(e) => setFormData({...formData, masterAddressProfileId: e.target.value})}
                        placeholder={masterProfiles.length === 0 ? 'No master address profiles — mark a profile as Master Address first' : 'Select master address profile…'}
                        options={masterProfiles.map(p => ({ value: p.id, label: `${p.name} — ${p.address}` }))}
                      />
                      <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">After checkout success, the order's shipping address will be changed to this profile's address.</p>
                    </div>
                  )}

                  {/* 429 Rate Limit Settings */}
                  <div className="border-t border-eclipse-border pt-3 mt-1">
                    <p className="text-[0.6875rem] font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2">429 Rate Limit Settings</p>
                    <div className="grid grid-cols-2 gap-3">
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">429 Retry Limit Per Proxy</label>
                        <input
                          type="number"
                          min="0"
                          value={formData.rateLimitRetryPerProxy}
                          onChange={(e) => { const v = parseInt(e.target.value); setFormData({...formData, rateLimitRetryPerProxy: isNaN(v) ? 100 : v}); }}
                          className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                        />
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">Retries per proxy before switching (0 = unlimited)</p>
                      </div>
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">429 Proxy Switch Amount</label>
                        <input
                          type="number"
                          min="0"
                          value={formData.rateLimitProxySwitches}
                          onChange={(e) => { const v = parseInt(e.target.value); setFormData({...formData, rateLimitProxySwitches: isNaN(v) ? 3 : v}); }}
                          className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                        />
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">Max proxy switches on 429 (0 = unlimited)</p>
                      </div>
                    </div>
                    <div className="mt-2">
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">429 Retry Proxy List</label>
                      <Select
                        value={formData.rateLimitProxyGroupId}
                        onChange={(e) => setFormData({...formData, rateLimitProxyGroupId: e.target.value})}
                        placeholder="Same as task proxy list (default)"
                        options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` }))}
                      />
                      <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">Proxy list to pull from on 429. Defaults to task proxy list.</p>
                    </div>
                  </div>

                  {/* Shape Block Settings */}
                  <div className="border-t border-eclipse-border pt-3 mt-1">
                    <p className="text-[0.6875rem] font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2">Shape Block Settings</p>
                    <div>
                      <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">Shape Block Max Retries</label>
                      <input
                        type="number"
                        min="0"
                        value={formData.shapeBlockMaxRetries}
                        onChange={(e) => { const v = parseInt(e.target.value); setFormData({...formData, shapeBlockMaxRetries: isNaN(v) ? 5 : v}); }}
                        className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                      />
                      <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">Max retries on Shape Block before stopping (0 = unlimited)</p>
                    </div>
                  </div>
                </>
              ) : (
                <>
                  {/* Monitor Task Fields */}
                  <div>
                    <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                      Monitor Mode
                    </label>
                    <Select
                      name="monitorMode"
                      value={formData.monitorMode}
                      onChange={handleInputChange}
                      options={[
                        { value: 'local', label: 'Local Monitor' },
                        { value: 'serverside', label: 'Serverside Monitor' },
                      ]}
                    />
                    <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                      {formData.monitorMode === 'local'
                        ? 'Run monitoring locally with headless Chrome'
                        : 'Connect to remote monitoring server'}
                    </p>
                  </div>

                  {/* Local Monitor Specific Fields */}
                  {formData.monitorMode === 'local' && (
                    <>
                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                          SKUs to Monitor
                        </label>
                        <textarea
                          name="monitorSKUs"
                          value={formData.monitorSKUs}
                          onChange={handleInputChange}
                          className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                          placeholder="Enter TCINs, comma-separated: 90085930, 90234523, ..."
                          rows="3"
                        />
                      </div>

                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                          Proxy Group
                        </label>
                        <Select
                          name="proxyGroupId"
                          value={formData.proxyGroupId}
                          onChange={handleInputChange}
                          placeholder="Select a proxy group"
                          options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` }))}
                        />
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                          Proxies to use for monitoring requests
                        </p>
                      </div>

                      <div>
                        <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                          Monitor Delay (milliseconds)
                        </label>
                        <input
                          type="number"
                          name="monitorDelay"
                          min="500"
                          max="10000"
                          step="100"
                          value={formData.monitorDelay}
                          onChange={handleInputChange}
                          className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                        />
                        <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                          Time between sweeps in milliseconds
                        </p>
                      </div>

                      {modalMode === 'create' && (
                        <div>
                          <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                            Quantity
                          </label>
                          <input
                            type="number"
                            name="monitorQty"
                            min="1"
                            max="50"
                            step="1"
                            value={formData.monitorQty}
                            onChange={handleInputChange}
                            className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors"
                          />
                          <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                            Number of monitor tasks to create with these settings
                          </p>
                        </div>
                      )}
                    </>
                  )}

                  {/* Serverside Monitor Info */}
                  {formData.monitorMode === 'serverside' && (
                    <div className="bg-eclipse-purple/10 border border-eclipse-purple/30 rounded-lg p-4">
                      <p className="text-sm text-eclipse-text">
                        Serverside monitoring uses the remote server's configuration. No additional settings required.
                      </p>
                    </div>
                  )}
                </>
              )}

            </div>

            {/* Footer */}
            <div className="flex gap-2 justify-end px-5 py-3 border-t border-eclipse-border shrink-0">
              <button
                onClick={() => setShowModal(false)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={handleSave}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                {modalMode === 'create' ? 'Create Task' : 'Update Task'}
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Group Creation Modal */}
      {showGroupModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-card rounded-2xl p-6 w-96 border border-eclipse-border shadow-sm">
            <div className="flex justify-between items-center mb-4">
              <h2 className="text-lg font-bold text-eclipse-text">Create Task Group</h2>
              <button
                onClick={() => {
                  setShowGroupModal(false);
                  setNewGroupName('');
                }}
                className="text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
              >
                <X size={20} />
              </button>
            </div>

            <input
              type="text"
              value={newGroupName}
              onChange={(e) => setNewGroupName(e.target.value)}
              placeholder="Group name (e.g., Priority, Standard)"
              className="w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-4 py-2 text-eclipse-text focus:border-eclipse-purple focus:ring-2 focus:ring-eclipse-purple/20 focus:outline-none mb-4 transition-all duration-200"
              autoFocus
              onKeyPress={(e) => {
                if (e.key === 'Enter') handleCreateGroup();
              }}
            />

            <div className="flex gap-3 justify-end">
              <button
                onClick={() => {
                  setShowGroupModal(false);
                  setNewGroupName('');
                }}
                className="px-4 py-2 bg-eclipse-slate hover:bg-eclipse-border text-eclipse-text rounded-lg transition-all duration-200"
              >
                Cancel
              </button>
              <button
                onClick={handleCreateGroup}
                className="flex items-center gap-2 px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm transition-all duration-200"
              >
                <Plus size={16} />
                Create Group
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Logs Modal */}
      {showLogModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-card rounded-xl w-[800px] h-[600px] border border-eclipse-border shadow-sm flex flex-col">
            {/* Header */}
            <div className="flex justify-between items-center p-6 border-b border-eclipse-border">
              <div>
                <h2 className="text-lg font-bold text-eclipse-text">Task Logs</h2>
                <p className="text-sm text-eclipse-text-secondary mt-1">
                  {selectedTaskForLogs ? getAccountEmail(selectedTaskForLogs.accountId) : 'Unknown Task'}
                </p>
              </div>
              <button
                onClick={() => setShowLogModal(false)}
                className="text-eclipse-text-secondary hover:text-eclipse-text transition-colors"
              >
                <X size={20} />
              </button>
            </div>

            {/* Scrollable Log Content */}
            <div
              className="flex-1 overflow-y-auto p-6 bg-eclipse-bg font-mono text-sm"
              onScroll={handleLogScroll}
            >
              {currentTaskLogs.length === 0 ? (
                <div className="text-center text-eclipse-text-secondary py-8">
                  No logs available for this task
                </div>
              ) : (
                <div className="space-y-1">
                  {currentTaskLogs.map((log, index) => (
                    <div
                      key={index}
                      className="text-eclipse-text hover:bg-eclipse-bg-elevated px-2 py-1 rounded transition-colors"
                    >
                      {log}
                    </div>
                  ))}
                  <div ref={logEndRef} />
                </div>
              )}
            </div>

            {/* Footer with Actions */}
            <div className="p-4 border-t border-eclipse-border flex justify-between items-center">
              <div className="flex items-center gap-4">
                <div className="text-xs text-eclipse-text-secondary">
                  {currentTaskLogs.length} log entries
                </div>
                <label className="flex items-center gap-2 text-xs text-eclipse-text-secondary cursor-pointer">
                  <input
                    type="checkbox"
                    checked={autoScroll}
                    onChange={(e) => setAutoScroll(e.target.checked)}
                    className="rounded"
                  />
                  Auto-scroll
                </label>
              </div>
              <button
                onClick={() => {
                  // Export logs to file
                  const blob = new Blob([currentTaskLogs.join('\n')], { type: 'text/plain' });
                  const url = URL.createObjectURL(blob);
                  const a = document.createElement('a');
                  a.href = url;
                  a.download = `task_${selectedTaskForLogs?.id}_logs.txt`;
                  a.click();
                  URL.revokeObjectURL(url);
                }}
                className="px-3 py-1 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded text-sm transition-all"
              >
                Export Logs
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Bulk Set Proxy Group Modal */}
      {showBulkProxyModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50" onClick={(e) => { if (e.target === e.currentTarget) setShowBulkProxyModal(false); }}>
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-sm w-full border border-eclipse-border shadow-lg flex flex-col">
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border">
              <h2 className="text-sm font-semibold text-eclipse-text">Set Proxy Group</h2>
              <button onClick={() => setShowBulkProxyModal(false)} className="text-eclipse-text-dim hover:text-eclipse-text">
                <X size={16} />
              </button>
            </div>
            <div className="px-5 py-4 space-y-3">
              <p className="text-[0.75rem] text-eclipse-text-secondary">
                Assign a proxy group to {bulkProxyTargets.length} task{bulkProxyTargets.length === 1 ? '' : 's'}. Pick localhost to run direct.
              </p>
              <Select
                value={bulkProxyValue}
                onChange={(e) => setBulkProxyValue(e.target.value)}
                options={[
                  { value: '', label: 'localhost (direct)' },
                  ...proxyGroups.map(g => ({
                    value: g.id,
                    label: `${g.name} (${g.proxies?.length || 0} proxies)`,
                  })),
                ]}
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
                  const results = await Promise.allSettled(bulkProxyTargets.map(id => UpdateTaskProxyGroup(id, bulkProxyValue)));
                  const failed = results.filter(r => r.status === 'rejected').length;
                  const updated = results.length - failed;
                  setShowBulkProxyModal(false);
                  loadTasks();
                  if (failed > 0) {
                    setDialog({ title: 'Partial Update', message: `Updated ${updated} task${updated === 1 ? '' : 's'}, ${failed} failed.`, confirmText: 'OK', onConfirm: () => setDialog(null) });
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

      {/* Bulk Edit Modal */}
      {showBulkEditModal && (() => {
        const selTaskTypeSet = [...new Set(selectedTasks.map(id => {
          const tk = tasks.find(t => t.id === id);
          return tk?.task_type || 'checkout';
        }))];
        const checkoutTaskIds = selectedTasks.filter(id => {
          const tk = tasks.find(t => t.id === id);
          return !tk || tk.task_type !== 'monitor';
        });
        const monitorTaskIds = selectedTasks.filter(id => {
          const tk = tasks.find(t => t.id === id);
          return tk?.task_type === 'monitor';
        });

        const TYPE_LABELS = { checkout: 'Checkout Tasks', test_and_cancel: 'Test & Cancel Tasks', monitor: 'Monitor Tasks' };
        const editCount = bulkEditTaskType === 'monitor' ? monitorTaskIds.length : checkoutTaskIds.length;

        const handleCheckoutApply = async () => {
          try {
            const tasksToUpdate = bulkEditTaskType === 'monitor' ? monitorTaskIds : checkoutTaskIds;
            if (tasksToUpdate.length === 0) {
              setDialog({ title: 'No Tasks', message: 'No tasks of this type to update.', confirmText: 'OK', onConfirm: () => setDialog(null) });
              return;
            }
            const updates = {};
            if (bulkEditData.accountId) updates.accountId = bulkEditData.accountId;
            if (bulkEditData.profileId) updates.profileId = bulkEditData.profileId;
            if (bulkEditData.proxyGroupID !== '') updates.proxyGroupID = bulkEditData.proxyGroupID;
            if (bulkEditData.allowedSKUs) updates.allowedSKUs = bulkEditData.allowedSKUs.split(',').map(s => s.trim()).filter(s => s);
            if (bulkEditData.quantity) updates.quantity = parseInt(bulkEditData.quantity);
            if (bulkEditData.maxCheckoutAttempts !== '') updates.maxCheckoutAttempts = parseInt(bulkEditData.maxCheckoutAttempts);
            if (bulkEditData.stopAfterSuccess !== '') updates.stopAfterSuccess = bulkEditData.stopAfterSuccess === 'true';
            if (bulkEditData.fastMode !== '') updates.fastMode = bulkEditData.fastMode === 'true';
            if (bulkEditData.stopOnATC !== '') updates.stopOnATC = bulkEditData.stopOnATC === 'true';
            if (bulkEditData.rateLimitRetryPerProxy !== '') updates.rateLimitRetryPerProxy = parseInt(bulkEditData.rateLimitRetryPerProxy);
            if (bulkEditData.rateLimitProxySwitches !== '') updates.rateLimitProxySwitches = parseInt(bulkEditData.rateLimitProxySwitches);
            if (bulkEditData.rateLimitProxyGroupId !== '') updates.rateLimitProxyGroupId = bulkEditData.rateLimitProxyGroupId;
            if (bulkEditData.shapeBlockMaxRetries !== '') updates.shapeBlockMaxRetries = parseInt(bulkEditData.shapeBlockMaxRetries);
            if (Object.keys(updates).length === 0) {
              setDialog({ title: 'No Changes', message: 'No changes to apply.', confirmText: 'OK', onConfirm: () => setDialog(null) });
              return;
            }
            await BulkUpdateTasks(tasksToUpdate, updates);
            resetBulkEdit();
            setSelectedTasks([]);
            loadTasks();
          } catch (err) {
            setDialog({ title: 'Error', message: `Failed to bulk update: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
          }
        };

        const handleMonitorApply = async () => {
          try {
            if (monitorTaskIds.length === 0) {
              setDialog({ title: 'No Tasks', message: 'No monitor tasks to update.', confirmText: 'OK', onConfirm: () => setDialog(null) });
              return;
            }
            const updates = {};
            if (bulkMonitorEditData.skus) updates.skus = bulkMonitorEditData.skus.split(',').map(s => s.trim()).filter(s => s);
            if (bulkMonitorEditData.proxyGroupID) updates.proxyGroupID = bulkMonitorEditData.proxyGroupID;
            if (bulkMonitorEditData.monitorDelay) updates.monitorDelay = parseInt(bulkMonitorEditData.monitorDelay);
            if (Object.keys(updates).length === 0) {
              setDialog({ title: 'No Changes', message: 'No changes to apply.', confirmText: 'OK', onConfirm: () => setDialog(null) });
              return;
            }
            await BulkUpdateMonitorTasks(monitorTaskIds, updates);
            resetBulkEdit();
            setSelectedTasks([]);
            loadTasks();
          } catch (err) {
            setDialog({ title: 'Error', message: `Failed to bulk update monitors: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
          }
        };

        const inputCls = "w-full bg-eclipse-slate border border-eclipse-border rounded-lg px-4 py-2.5 text-sm text-eclipse-text placeholder-eclipse-text-secondary/50 focus:border-eclipse-purple focus:outline-none focus:ring-2 focus:ring-eclipse-purple/20 transition-all";
        const hintCls = "text-[0.6875rem] text-eclipse-text-dim mt-0.5";
        const labelCls = "text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide mb-2 block";

        return (
          <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
            <div className="bg-eclipse-bg-card rounded-xl w-[600px] max-h-[90vh] flex flex-col border border-eclipse-border shadow-sm">
              {/* Header */}
              <div className="flex justify-between items-center p-6 border-b border-eclipse-border flex-shrink-0">
                <div className="flex items-center gap-3">
                  {bulkEditTaskType && selTaskTypeSet.length > 1 && (
                    <button
                      onClick={() => setBulkEditTaskType('')}
                      className="text-eclipse-text-secondary hover:text-eclipse-text transition-colors text-sm"
                      title="Back to type selection"
                    >
                      ←
                    </button>
                  )}
                  <div>
                    <h2 className="text-lg font-bold text-eclipse-text">
                      {bulkEditTaskType ? `Bulk Edit ${TYPE_LABELS[bulkEditTaskType] || 'Tasks'}` : 'Bulk Edit Tasks'}
                    </h2>
                    <p className="text-sm text-eclipse-text-secondary mt-1">
                      {bulkEditTaskType
                        ? `Editing ${editCount} tasks • Leave fields empty to keep unchanged`
                        : `${selectedTasks.length} tasks selected — choose which type to edit`}
                    </p>
                  </div>
                </div>
                <button onClick={resetBulkEdit} className="text-eclipse-text-secondary hover:text-eclipse-text transition-colors">
                  <X size={20} />
                </button>
              </div>

              {/* Task type picker */}
              {!bulkEditTaskType && (
                <div className="p-6 space-y-3 overflow-y-auto flex-1">
                  <p className="text-sm text-eclipse-text-secondary mb-4">
                    Your selection contains multiple task types. Choose which type to bulk edit:
                  </p>
                  {selTaskTypeSet.filter(t => t !== 'monitor').length > 0 && (
                    <button
                      onClick={() => setBulkEditTaskType('checkout')}
                      className="w-full flex items-center justify-between px-4 py-3 bg-eclipse-slate border border-eclipse-border rounded-lg hover:border-eclipse-purple hover:bg-eclipse-purple/10 transition-all text-left"
                    >
                      <div>
                        <p className="text-sm font-semibold text-eclipse-text">Checkout Tasks</p>
                        <p className="text-xs text-eclipse-text-secondary mt-0.5">Account, profile, SKUs, 429 settings, shape block</p>
                      </div>
                      <span className="text-xs text-eclipse-text-dim bg-eclipse-bg px-2 py-1 rounded-md">{checkoutTaskIds.length} tasks</span>
                    </button>
                  )}
                  {selTaskTypeSet.includes('monitor') && (
                    <button
                      onClick={() => setBulkEditTaskType('monitor')}
                      className="w-full flex items-center justify-between px-4 py-3 bg-eclipse-slate border border-eclipse-border rounded-lg hover:border-eclipse-purple hover:bg-eclipse-purple/10 transition-all text-left"
                    >
                      <div>
                        <p className="text-sm font-semibold text-eclipse-text">Monitor Tasks</p>
                        <p className="text-xs text-eclipse-text-secondary mt-0.5">SKUs to monitor, proxy group, sweep delay</p>
                      </div>
                      <span className="text-xs text-eclipse-text-dim bg-eclipse-bg px-2 py-1 rounded-md">{monitorTaskIds.length} tasks</span>
                    </button>
                  )}
                </div>
              )}

              {/* Checkout / Test-and-Cancel bulk edit form */}
              {(bulkEditTaskType === 'checkout' || bulkEditTaskType === 'test_and_cancel') && (
                <>
                  <div className="p-6 space-y-4 overflow-y-auto flex-1">
                    <div>
                      <label className={labelCls}>Account (empty = no change)</label>
                      <Select
                        value={bulkEditData.accountId}
                        onChange={(e) => setBulkEditData({ ...bulkEditData, accountId: e.target.value })}
                        placeholder="Keep unchanged"
                        options={accounts.map(acc => ({ value: acc.id, label: acc.email }))}
                      />
                    </div>
                    <div>
                      <label className={labelCls}>Profile (empty = no change)</label>
                      <Select
                        value={bulkEditData.profileId}
                        onChange={(e) => setBulkEditData({ ...bulkEditData, profileId: e.target.value })}
                        placeholder="Keep unchanged"
                        options={profiles.map(p => ({ value: p.id, label: p.name || p.first_name || 'Unnamed' }))}
                      />
                    </div>
                    <div>
                      <label className={labelCls}>SKU List (empty = no change)</label>
                      <textarea
                        value={bulkEditData.allowedSKUs}
                        onChange={(e) => setBulkEditData({ ...bulkEditData, allowedSKUs: e.target.value })}
                        placeholder="Leave empty to keep existing SKUs..."
                        rows={3}
                        className={inputCls}
                      />
                      <p className={hintCls}>Comma-separated SKUs/TCINs</p>
                    </div>
                    <div>
                      <label className={labelCls}>Quantity (empty = no change)</label>
                      <input
                        type="number"
                        value={bulkEditData.quantity}
                        onChange={(e) => setBulkEditData({ ...bulkEditData, quantity: e.target.value })}
                        placeholder="Leave empty to keep unchanged..."
                        className={inputCls}
                      />
                    </div>
                    <div>
                      <label className={labelCls}>Proxy Group (empty = no change)</label>
                      <Select
                        value={bulkEditData.proxyGroupID}
                        onChange={(e) => setBulkEditData({ ...bulkEditData, proxyGroupID: e.target.value })}
                        placeholder="Keep unchanged"
                        options={[
                          { value: 'localhost', label: 'Localhost (direct)' },
                          ...proxyGroups.map(g => ({ value: g.id, label: g.name }))
                        ]}
                      />
                    </div>

                    {/* Checkout Settings */}
                    <div className="border border-eclipse-border rounded-lg p-4 space-y-4">
                      <p className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide">Checkout Settings</p>
                      <div>
                        <label className={labelCls}>Max Checkout Attempts (empty = no change)</label>
                        <input
                          type="number"
                          value={bulkEditData.maxCheckoutAttempts}
                          onChange={(e) => setBulkEditData({ ...bulkEditData, maxCheckoutAttempts: e.target.value })}
                          placeholder="Leave empty to keep unchanged..."
                          className={inputCls}
                        />
                        <p className={hintCls}>0 = unlimited</p>
                      </div>
                      {[
                        { key: 'stopAfterSuccess', label: 'Stop after successful checkout' },
                        { key: 'fastMode', label: 'Fast Mode (Skip CVV)' },
                        { key: 'stopOnATC', label: 'Stop on ATC' },
                      ].map(({ key, label }) => (
                        <div key={key}>
                          <label className={labelCls}>{label}</label>
                          <Select
                            value={bulkEditData[key]}
                            onChange={(e) => setBulkEditData({ ...bulkEditData, [key]: e.target.value })}
                            placeholder="Keep unchanged"
                            options={[{ value: 'true', label: 'Enable' }, { value: 'false', label: 'Disable' }]}
                          />
                        </div>
                      ))}
                    </div>

                    {/* 429 Rate Limit Settings */}
                    <div className="border border-eclipse-border rounded-lg p-4 space-y-4">
                      <p className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide">429 Rate Limit Settings</p>
                      <div className="grid grid-cols-2 gap-3">
                        <div>
                          <label className={labelCls}>429 Retry Limit Per Proxy</label>
                          <input
                            type="number"
                            min="0"
                            value={bulkEditData.rateLimitRetryPerProxy}
                            onChange={(e) => setBulkEditData({ ...bulkEditData, rateLimitRetryPerProxy: e.target.value })}
                            placeholder="Keep unchanged..."
                            className={inputCls}
                          />
                          <p className={hintCls}>Retries per proxy before switching (0 = unlimited)</p>
                        </div>
                        <div>
                          <label className={labelCls}>429 Proxy Switch Amount</label>
                          <input
                            type="number"
                            min="0"
                            value={bulkEditData.rateLimitProxySwitches}
                            onChange={(e) => setBulkEditData({ ...bulkEditData, rateLimitProxySwitches: e.target.value })}
                            placeholder="Keep unchanged..."
                            className={inputCls}
                          />
                          <p className={hintCls}>Max proxy switches on 429 (0 = unlimited)</p>
                        </div>
                      </div>
                      <div>
                        <label className={labelCls}>429 Retry Proxy List</label>
                        <Select
                          value={bulkEditData.rateLimitProxyGroupId}
                          onChange={(e) => setBulkEditData({ ...bulkEditData, rateLimitProxyGroupId: e.target.value })}
                          placeholder="Same as task proxy list (keep unchanged)"
                          options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` }))}
                        />
                        <p className={hintCls}>Proxy list to pull from on 429. Defaults to task proxy list.</p>
                      </div>
                    </div>

                    {/* Shape Block Settings */}
                    <div className="border border-eclipse-border rounded-lg p-4 space-y-4">
                      <p className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wide">Shape Block Settings</p>
                      <div>
                        <label className={labelCls}>Shape Block Max Retries</label>
                        <input
                          type="number"
                          min="0"
                          value={bulkEditData.shapeBlockMaxRetries}
                          onChange={(e) => setBulkEditData({ ...bulkEditData, shapeBlockMaxRetries: e.target.value })}
                          placeholder="Keep unchanged..."
                          className={inputCls}
                        />
                        <p className={hintCls}>Max retries on Shape Block before stopping (0 = unlimited)</p>
                      </div>
                    </div>
                  </div>

                  <div className="p-6 border-t border-eclipse-border flex justify-end gap-3 flex-shrink-0">
                    <button onClick={resetBulkEdit} className="px-4 py-2 border border-eclipse-border text-eclipse-text hover:bg-eclipse-purple/10 hover:border-eclipse-purple rounded-lg transition-all">
                      Cancel
                    </button>
                    <button
                      onClick={handleCheckoutApply}
                      className="px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm transition-all"
                    >
                      Apply to {editCount} Tasks
                    </button>
                  </div>
                </>
              )}

              {/* Monitor bulk edit form */}
              {bulkEditTaskType === 'monitor' && (
                <>
                  <div className="p-6 space-y-4 overflow-y-auto flex-1">
                    <div>
                      <label className={labelCls}>SKUs to Monitor (empty = no change)</label>
                      <textarea
                        value={bulkMonitorEditData.skus}
                        onChange={(e) => setBulkMonitorEditData({ ...bulkMonitorEditData, skus: e.target.value })}
                        placeholder="Leave empty to keep existing SKUs..."
                        rows={4}
                        className={inputCls}
                      />
                      <p className={hintCls}>Comma-separated TCINs</p>
                    </div>
                    <div>
                      <label className={labelCls}>Proxy Group (empty = no change)</label>
                      <Select
                        value={bulkMonitorEditData.proxyGroupID}
                        onChange={(e) => setBulkMonitorEditData({ ...bulkMonitorEditData, proxyGroupID: e.target.value })}
                        placeholder="Keep unchanged"
                        options={proxyGroups.map(g => ({ value: g.id, label: `${g.name} (${g.proxies?.length || 0} proxies)` }))}
                      />
                      <p className={hintCls}>Proxies to use for monitoring requests</p>
                    </div>
                    <div>
                      <label className={labelCls}>Monitor Delay (milliseconds)</label>
                      <input
                        type="number"
                        min="100"
                        value={bulkMonitorEditData.monitorDelay}
                        onChange={(e) => setBulkMonitorEditData({ ...bulkMonitorEditData, monitorDelay: e.target.value })}
                        placeholder="Leave empty to keep unchanged..."
                        className={inputCls}
                      />
                      <p className={hintCls}>Time between sweeps in milliseconds</p>
                    </div>
                  </div>

                  <div className="p-6 border-t border-eclipse-border flex justify-end gap-3 flex-shrink-0">
                    <button onClick={resetBulkEdit} className="px-4 py-2 border border-eclipse-border text-eclipse-text hover:bg-eclipse-purple/10 hover:border-eclipse-purple rounded-lg transition-all">
                      Cancel
                    </button>
                    <button
                      onClick={handleMonitorApply}
                      className="px-4 py-2 bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg shadow-sm transition-all"
                    >
                      Apply to {monitorTaskIds.length} Tasks
                    </button>
                  </div>
                </>
              )}
            </div>
          </div>
        );
      })()}
      {/* Custom Dialog */}
      {dialog && (
        <ConfirmDialog
          title={dialog.title}
          message={dialog.message}
          confirmText={dialog.confirmText}
          variant={dialog.variant}
          onConfirm={dialog.onConfirm}
          onCancel={() => setDialog(null)}
        />
      )}
    </div>
  );
}

export default Tasks;
