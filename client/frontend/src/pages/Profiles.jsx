import React, { useState, useEffect, useRef } from 'react';
import { Plus, Edit2, Trash2, Save, X, User, CreditCard, Upload, Search } from 'lucide-react';
import ConfirmDialog from '../components/ConfirmDialog';
import Select from '../components/Select';
import {
  GetAllProfiles, CreateProfile, UpdateProfile, DeleteProfile,
  GetAllProfileGroups, CreateProfileGroup, DeleteProfileGroup,
  AddProfileToGroup, RemoveProfileFromGroup, ImportAYCDProfiles,
  BulkUpdateProfileEmails
} from '../../wailsjs/go/main/App';
import { EventsOn, EventsOff } from '../../wailsjs/runtime/runtime';

function Profiles() {
  const [profiles, setProfiles] = useState([]);
  const [groups, setGroups] = useState([]);
  const [selectedGroup, setSelectedGroup] = useState(null);
  const [showModal, setShowModal] = useState(false);
  const [showGroupModal, setShowGroupModal] = useState(false);
  const [newGroupName, setNewGroupName] = useState('');
  const [editingProfile, setEditingProfile] = useState(null);
  const [formData, setFormData] = useState({
    name: '',
    email: '',
    shipFirstName: '',
    shipLastName: '',
    shipAddress1: '',
    shipAddress2: '',
    shipCity: '',
    shipState: '',
    shipZip: '',
    shipPhone: '',
    billFirstName: '',
    billLastName: '',
    billAddress1: '',
    billAddress2: '',
    billCity: '',
    billState: '',
    billZip: '',
    billPhone: '',
    cardNumber: '',
    cardName: '',
    cardMonth: '',
    cardYear: '',
    cardCVV: '',
    cardType: 'visa',
    isMasterAddress: false,
  });
  const [sameAsShipping, setSameAsShipping] = useState(true);
  const [dialog, setDialog] = useState(null);
  const [contextMenu, setContextMenu] = useState(null);
  const [selectedProfiles, setSelectedProfiles] = useState(new Set());
  const [lastSelectedIndex, setLastSelectedIndex] = useState(null);
  const [showDistributeModal, setShowDistributeModal] = useState(false);
  const [distributeText, setDistributeText] = useState('');
  // Snapshot of selected profile IDs at the moment "Distribute" was clicked
  // so the modal remains stable even if the selection changes underneath.
  const [distributeTargets, setDistributeTargets] = useState([]);
  const [searchQuery, setSearchQuery] = useState('');
  const fileInputRef = useRef(null);

  const handleAYCDImport = async (e) => {
    const file = e.target.files?.[0];
    if (!file) return;
    e.target.value = ''; // reset so same file can be re-selected
    try {
      const text = await file.text();
      const groupID = selectedGroup || '';
      const count = await ImportAYCDProfiles(groupID, text);
      setDialog({ title: 'Import Complete', message: `Successfully imported ${count} profiles from AYCD.`, confirmText: 'OK', onConfirm: () => setDialog(null) });
      loadProfiles();
      loadGroups();
    } catch (err) {
      setDialog({ title: 'Import Failed', message: `${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  useEffect(() => {
    loadProfiles();
    loadGroups();

    // Listen for group updates
    EventsOn('profile_groups:updated', loadGroups);

    return () => {
      EventsOff('profile_groups:updated');
    };
  }, []);

  const loadProfiles = async () => {
    try {
      const data = await GetAllProfiles();
      setProfiles(data || []);
    } catch (err) {
      console.error('Failed to load profiles:', err);
    }
  };

  const loadGroups = async () => {
    try {
      const data = await GetAllProfileGroups();
      setGroups(data || []);
    } catch (err) {
      console.error('Failed to load profile groups:', err);
    }
  };

  const handleCreate = () => {
    setEditingProfile(null);
    setFormData({
      name: '',
      email: '',
      shipFirstName: '',
      shipLastName: '',
      shipAddress1: '',
      shipAddress2: '',
      shipCity: '',
      shipState: '',
      shipZip: '',
      shipPhone: '',
      billFirstName: '',
      billLastName: '',
      billAddress1: '',
      billAddress2: '',
      billCity: '',
      billState: '',
      billZip: '',
      billPhone: '',
      cardNumber: '',
      cardName: '',
      cardMonth: '',
      cardYear: '',
      cardCVV: '',
      cardType: 'visa',
      isMasterAddress: false,
    });
    setSameAsShipping(true);
    setShowModal(true);
  };

  const handleEdit = (profile) => {
    // Debug logging to verify data loading
    console.log('Editing profile:', profile);
    console.log('Shipping address:', profile.shipping_address);
    console.log('Billing address:', profile.billing_address);
    console.log('Card info:', profile.card_info);

    setEditingProfile(profile);
    setFormData({
      name: profile.name || '',
      email: profile.email || '',
      // Shipping (snake_case in JSON)
      shipFirstName: profile.shipping_address?.first_name || '',
      shipLastName: profile.shipping_address?.last_name || '',
      shipAddress1: profile.shipping_address?.address_line1 || '',
      shipAddress2: profile.shipping_address?.address_line2 || '',
      shipCity: profile.shipping_address?.city || '',
      shipState: profile.shipping_address?.state || '',
      shipZip: profile.shipping_address?.zip_code || '',
      shipPhone: profile.shipping_address?.phone_number || '',
      // Billing (camelCase in JSON)
      billFirstName: profile.billing_address?.firstName || '',
      billLastName: profile.billing_address?.lastName || '',
      billAddress1: profile.billing_address?.addressLine1 || '',
      billAddress2: profile.billing_address?.addressLine2 || '',
      billCity: profile.billing_address?.city || '',
      billState: profile.billing_address?.state || '',
      billZip: profile.billing_address?.zipCode || '',
      billPhone: profile.billing_address?.phone || '',  // FIX: Add missing billPhone mapping
      // Card (camelCase in JSON)
      cardNumber: profile.card_info?.cardNumber || '',
      cardName: profile.card_info?.cardName || '',
      cardMonth: profile.card_info?.expiryMonth || '',
      cardYear: profile.card_info?.expiryYear || '',
      cardCVV: profile.card_info?.cvv || '',
      cardType: profile.card_info?.cardType || 'visa',
      isMasterAddress: profile.is_master_address || false,
    });
    setSameAsShipping(
      profile.billing_address?.firstName === profile.shipping_address?.first_name &&
      profile.billing_address?.addressLine1 === profile.shipping_address?.address_line1
    );
    setShowModal(true);
  };

  const handleSave = async () => {
    try {
      // Transform frontend camelCase to backend snake_case
      const profileData = {
        name: formData.name,
        email: formData.email,

        // Shipping address - snake_case with underscores
        ship_first_name: formData.shipFirstName,
        ship_last_name: formData.shipLastName,
        ship_address1: formData.shipAddress1,
        ship_address2: formData.shipAddress2,
        ship_city: formData.shipCity,
        ship_state: formData.shipState,
        ship_zip: formData.shipZip,
        ship_phone: formData.shipPhone,

        // Billing address - snake_case with underscores
        bill_first_name: sameAsShipping ? formData.shipFirstName : formData.billFirstName,
        bill_last_name: sameAsShipping ? formData.shipLastName : formData.billLastName,
        bill_address1: sameAsShipping ? formData.shipAddress1 : formData.billAddress1,
        bill_address2: sameAsShipping ? formData.shipAddress2 : formData.billAddress2,
        bill_city: sameAsShipping ? formData.shipCity : formData.billCity,
        bill_state: sameAsShipping ? formData.shipState : formData.billState,
        bill_zip: sameAsShipping ? formData.shipZip : formData.billZip,
        bill_phone: formData.shipPhone, // Always use shipping phone

        // Card info - snake_case with underscores
        card_number: formData.cardNumber,
        card_name: formData.cardName,
        card_month: formData.cardMonth,
        card_year: formData.cardYear,
        card_cvv: formData.cardCVV,
        card_type: formData.cardType,

        is_master_address: formData.isMasterAddress ? 'true' : 'false',
      };

      if (editingProfile) {
        await UpdateProfile(editingProfile.id, profileData);
      } else {
        await CreateProfile(profileData);
      }

      setShowModal(false);
      loadProfiles();
    } catch (err) {
      setDialog({ title: 'Error', message: `Failed to save profile: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
    }
  };

  const handleDelete = async (profileId) => {
    setDialog({
      title: 'Delete Profile',
      message: 'Delete this profile? This action cannot be undone.',
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteProfile(profileId);
          loadProfiles();
        } catch (err) {
          setDialog({ title: 'Error', message: `Failed to delete profile: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
        }
      }
    });
  };

  const handleInputChange = (e) => {
    setFormData({
      ...formData,
      [e.target.name]: e.target.value,
    });
  };

  const handleCreateGroup = async () => {
    if (!newGroupName.trim()) {
      setDialog({ title: 'Missing Name', message: 'Please enter a group name.', confirmText: 'OK', onConfirm: () => setDialog(null) });
      return;
    }

    try {
      await CreateProfileGroup(newGroupName);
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
      message: `Delete "${group?.name || 'this group'}"? Profiles will not be deleted, only the group.`,
      confirmText: 'Delete',
      variant: 'destructive',
      onConfirm: async () => {
        setDialog(null);
        try {
          await DeleteProfileGroup(groupID);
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

  const handleProfileClick = (profile, index, event) => {
    if (event.ctrlKey || event.metaKey) {
      setSelectedProfiles(prev => {
        const next = new Set(prev);
        if (next.has(profile.id)) next.delete(profile.id);
        else next.add(profile.id);
        return next;
      });
      setLastSelectedIndex(index);
    } else if (event.shiftKey && lastSelectedIndex !== null) {
      const start = Math.min(lastSelectedIndex, index);
      const end = Math.max(lastSelectedIndex, index);
      const rangeIds = filteredProfiles.slice(start, end + 1).map(p => p.id);
      setSelectedProfiles(prev => new Set([...prev, ...rangeIds]));
    } else {
      if (selectedProfiles.size === 1 && selectedProfiles.has(profile.id)) {
        setSelectedProfiles(new Set());
        setLastSelectedIndex(null);
      } else {
        setSelectedProfiles(new Set([profile.id]));
        setLastSelectedIndex(index);
      }
    }
  };

  // Filter profiles by selected group, then by search query
  const filteredProfiles = (() => {
    let result = selectedGroup
      ? profiles.filter(p => {
          const group = groups.find(g => g.id === selectedGroup);
          return group?.profile_ids?.includes(p.id);
        })
      : profiles;
    if (searchQuery.trim()) {
      const q = searchQuery.toLowerCase();
      result = result.filter(p => {
        const sa = p.shipping_address || {};
        const ba = p.billing_address || {};
        const ci = p.card_info || {};
        return [
          p.name, p.email,
          sa.first_name, sa.last_name, sa.address_line1, sa.address_line2,
          sa.city, sa.state, sa.zip_code, sa.phone_number,
          ba.firstName, ba.lastName, ba.addressLine1, ba.addressLine2,
          ba.city, ba.state, ba.zipCode,
          ci.cardType, ci.cardNumber, ci.cardName,
        ].some(v => v && String(v).toLowerCase().includes(q));
      });
    }
    return result;
  })();

  const inputClass = "w-full bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-1.5 text-[0.8125rem] text-eclipse-text focus:border-eclipse-purple/40 focus:outline-none transition-colors";

  return (
    <div className="h-full flex flex-col bg-eclipse-bg">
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
              {/* All Profiles */}
              <button
                onClick={() => setSelectedGroup(null)}
                className={`w-full px-3 py-2 text-left transition-colors ${
                  !selectedGroup
                    ? 'bg-eclipse-purple/10'
                    : 'hover:bg-eclipse-bg-card'
                }`}
              >
                <div className="flex items-center justify-between">
                  <span className="text-[0.8125rem] font-medium text-eclipse-text">All Profiles</span>
                  <span className="text-[0.6875rem] text-eclipse-text-dim">{profiles.length}</span>
                </div>
              </button>

              {/* Dynamic Groups */}
              {groups.map((group) => {
                const groupProfiles = profiles.filter(p =>
                  group.profile_ids?.includes(p.id)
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
                      <span className="text-[0.6875rem] text-eclipse-text-dim group-hover:opacity-0 transition-opacity">{groupProfiles.length}</span>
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
            setSelectedProfiles(new Set());
            setLastSelectedIndex(null);
          }
        }}>
          <div className="bg-eclipse-bg-elevated border border-eclipse-border rounded-xl overflow-hidden">
            {/* Table Header */}
            <div className="px-4 py-2.5 border-b border-eclipse-border flex items-center justify-between">
              <div className="flex items-center gap-3">
                <span className="text-xs text-eclipse-text-dim">
                  {filteredProfiles.length} total
                  {selectedProfiles.size > 0 && <> · <span className="text-eclipse-purple-light">{selectedProfiles.size} selected</span></>}
                </span>
              </div>
              <div className="flex gap-1.5 items-center">
                <div className="relative">
                  <Search className="absolute left-2 top-1/2 -translate-y-1/2 text-eclipse-text-dim pointer-events-none" size={11} />
                  <input
                    type="text"
                    placeholder="Search profiles..."
                    value={searchQuery}
                    onChange={(e) => setSearchQuery(e.target.value)}
                    className="pl-6 pr-3 py-1 bg-eclipse-bg border border-eclipse-border rounded-lg text-xs text-eclipse-text placeholder-eclipse-text-dim focus:outline-none focus:border-eclipse-purple transition-colors w-44"
                  />
                </div>
                <button
                  onClick={() => fileInputRef.current?.click()}
                  className="flex items-center gap-1.5 px-2.5 py-1 text-xs bg-eclipse-bg-card hover:bg-eclipse-bg-elevated text-eclipse-text border border-eclipse-border rounded-lg transition-colors"
                >
                  <Upload size={12} />
                  Import AYCD
                </button>
                <input
                  ref={fileInputRef}
                  type="file"
                  accept=".json"
                  className="hidden"
                  onChange={handleAYCDImport}
                />
                <button
                  onClick={handleCreate}
                  className="flex items-center gap-1.5 px-2.5 py-1 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
                >
                  <Plus size={12} />
                  Create Profile
                </button>
              </div>
            </div>

            {filteredProfiles.length === 0 ? (
              <div className="text-center py-12 text-eclipse-text-secondary">
                <p className="text-sm mb-1">{searchQuery.trim() ? 'No profiles match your search' : 'No profiles in this group'}</p>
                <p className="text-xs text-eclipse-text-dim">{searchQuery.trim() ? 'Try a different search term' : 'Create a profile or add existing profiles to this group'}</p>
              </div>
            ) : (
              <table className="w-full">
                <thead className="bg-eclipse-bg-elevated sticky top-0">
                  <tr>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Name</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Shipping</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Payment</th>
                    <th className="px-4 py-2 text-left text-[0.6875rem] font-medium text-eclipse-text-dim uppercase tracking-wider">Actions</th>
                  </tr>
                </thead>
                <tbody>
                  {filteredProfiles.map((profile, index) => (
                    <tr
                      key={profile.id}
                      className={`border-t border-eclipse-border transition-colors cursor-pointer select-none ${
                        selectedProfiles.has(profile.id)
                          ? 'bg-eclipse-purple/10'
                          : 'hover:bg-eclipse-bg-card'
                      }`}
                      onClick={(e) => {
                        if (e.target.tagName !== 'BUTTON' && !e.target.closest('button')) {
                          handleProfileClick(profile, index, e);
                        }
                      }}
                      onContextMenu={(e) => {
                        e.preventDefault();
                        if (!selectedProfiles.has(profile.id)) {
                          setSelectedProfiles(new Set([profile.id]));
                          setLastSelectedIndex(index);
                        }
                        setContextMenu({ x: e.clientX, y: e.clientY });
                      }}
                    >
                      <td className="px-4 py-2.5 text-[0.8125rem] font-medium text-eclipse-text">{profile.name}</td>
                      <td className="px-4 py-2.5">
                        <div className="text-[0.8125rem] text-eclipse-text truncate max-w-[240px]">{profile.shipping_address?.address_line1}</div>
                        {profile.shipping_address?.address_line2 && (
                          <div className="text-[0.75rem] text-eclipse-text-secondary truncate max-w-[240px]">{profile.shipping_address.address_line2}</div>
                        )}
                        <div className="text-[0.6875rem] text-eclipse-text-dim truncate max-w-[240px]">{profile.shipping_address?.city}, {profile.shipping_address?.state} {profile.shipping_address?.zip_code}</div>
                      </td>
                      <td className="px-4 py-2.5">
                        <span className="text-[0.8125rem] text-eclipse-text-secondary">
                          {profile.card_info?.cardType?.toUpperCase()}
                        </span>
                        <span className="text-[0.75rem] text-eclipse-text-dim font-mono ml-1.5">
                          •••• {profile.card_info?.cardNumber?.slice(-4) || '****'}
                        </span>
                      </td>
                      <td className="px-4 py-2.5">
                        <div className="flex gap-0.5">
                          <button
                            onClick={() => handleEdit(profile)}
                            className="p-1.5 text-eclipse-text-dim hover:text-eclipse-text hover:bg-eclipse-bg-card rounded transition-colors"
                            title="Edit"
                          >
                            <Edit2 size={13} />
                          </button>
                          <button
                            onClick={() => handleDelete(profile.id)}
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
            {selectedProfiles.size === 1 && (
              <button
                onClick={() => {
                  handleEdit(profiles.find(p => p.id === [...selectedProfiles][0]));
                  setContextMenu(null);
                }}
                className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
              >
                Edit
              </button>
            )}
            <button
              onClick={() => {
                // Preserve the row order from the visible (filtered) list so the
                // distribution is deterministic, not hash-set order.
                const selectedSet = selectedProfiles;
                const orderedIds = filteredProfiles
                  .filter(p => selectedSet.has(p.id))
                  .map(p => p.id);
                setDistributeTargets(orderedIds);
                setDistributeText('');
                setContextMenu(null);
                setShowDistributeModal(true);
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-eclipse-text-secondary hover:text-eclipse-text hover:bg-eclipse-bg-card transition-colors"
            >
              Distribute Emails{selectedProfiles.size > 1 ? ` (${selectedProfiles.size})` : ''}
            </button>
            <div className="h-px bg-eclipse-border my-1" />
            <button
              onClick={() => {
                const count = selectedProfiles.size;
                setContextMenu(null);
                setDialog({
                  title: 'Delete Profiles',
                  message: `Delete ${count} profile${count > 1 ? 's' : ''}? This cannot be undone.`,
                  confirmText: 'Delete',
                  variant: 'destructive',
                  onConfirm: async () => {
                    setDialog(null);
                    await Promise.all(Array.from(selectedProfiles).map(id => DeleteProfile(id)));
                    loadProfiles();
                    setSelectedProfiles(new Set());
                  }
                });
              }}
              className="w-full px-3 py-[5px] text-left text-[0.75rem] text-red-400/80 hover:text-red-400 hover:bg-red-500/10 transition-colors"
            >
              Delete{selectedProfiles.size > 1 ? ` (${selectedProfiles.size})` : ''}
            </button>
          </div>
        </div>
      )}
      {contextMenu && (
        <div className="fixed inset-0 z-40" onClick={() => setContextMenu(null)} onContextMenu={(e) => { e.preventDefault(); setContextMenu(null); }} />
      )}

      {/* Distribute Emails Modal */}
      {showDistributeModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50" onClick={(e) => { if (e.target === e.currentTarget) setShowDistributeModal(false); }}>
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-md w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border shrink-0">
              <h2 className="text-sm font-semibold text-eclipse-text">Distribute Emails</h2>
              <button
                onClick={() => setShowDistributeModal(false)}
                className="text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              >
                <X size={16} />
              </button>
            </div>

            <div className="overflow-y-auto px-5 py-4 space-y-3">
              <p className="text-[0.75rem] text-eclipse-text-secondary">
                Paste one email per line. Emails are assigned in order to the {distributeTargets.length} selected profile{distributeTargets.length === 1 ? '' : 's'}. Duplicates are ignored, and each email is used at most once. Extras are dropped.
              </p>
              <textarea
                value={distributeText}
                onChange={(e) => setDistributeText(e.target.value)}
                className="w-full h-48 bg-eclipse-bg border border-eclipse-border rounded-lg px-3 py-2 text-[0.8125rem] text-eclipse-text font-mono focus:border-eclipse-purple/40 focus:outline-none transition-colors resize-none"
                placeholder={"first@icloud.com\nsecond@icloud.com\nthird@icloud.com"}
                spellCheck={false}
              />
              {(() => {
                // Live preview of parse + match counts
                const seen = new Set();
                const parsed = distributeText
                  .split(/\r?\n/)
                  .map(s => s.trim())
                  .filter(s => s.length > 0)
                  .filter(s => {
                    const key = s.toLowerCase();
                    if (seen.has(key)) return false;
                    seen.add(key);
                    return true;
                  });
                const willAssign = Math.min(parsed.length, distributeTargets.length);
                const extraEmails = Math.max(0, parsed.length - distributeTargets.length);
                const extraProfiles = Math.max(0, distributeTargets.length - parsed.length);
                return (
                  <div className="text-[0.6875rem] text-eclipse-text-dim space-y-0.5">
                    <div>{parsed.length} unique email{parsed.length === 1 ? '' : 's'} parsed · {distributeTargets.length} profile{distributeTargets.length === 1 ? '' : 's'} selected</div>
                    <div className="text-eclipse-purple-light">Will assign {willAssign} email{willAssign === 1 ? '' : 's'}.</div>
                    {extraEmails > 0 && <div>{extraEmails} extra email{extraEmails === 1 ? '' : 's'} will be dropped.</div>}
                    {extraProfiles > 0 && <div>{extraProfiles} profile{extraProfiles === 1 ? '' : 's'} will keep their current email.</div>}
                  </div>
                );
              })()}
            </div>

            <div className="flex gap-2 justify-end px-5 py-3 border-t border-eclipse-border shrink-0">
              <button
                onClick={() => setShowDistributeModal(false)}
                className="px-3 py-1.5 text-xs text-eclipse-text-secondary hover:text-eclipse-text bg-eclipse-bg-card border border-eclipse-border rounded-lg transition-colors"
              >
                Cancel
              </button>
              <button
                onClick={async () => {
                  const seen = new Set();
                  const parsed = distributeText
                    .split(/\r?\n/)
                    .map(s => s.trim())
                    .filter(s => s.length > 0)
                    .filter(s => {
                      const key = s.toLowerCase();
                      if (seen.has(key)) return false;
                      seen.add(key);
                      return true;
                    });

                  if (parsed.length === 0 || distributeTargets.length === 0) {
                    setShowDistributeModal(false);
                    return;
                  }

                  const pairs = {};
                  const pairCount = Math.min(parsed.length, distributeTargets.length);
                  for (let i = 0; i < pairCount; i++) {
                    pairs[distributeTargets[i]] = parsed[i];
                  }

                  try {
                    const updated = await BulkUpdateProfileEmails(pairs);
                    setShowDistributeModal(false);
                    loadProfiles();
                    const extraEmails = Math.max(0, parsed.length - distributeTargets.length);
                    const extraProfiles = Math.max(0, distributeTargets.length - parsed.length);
                    let msg = `Assigned ${updated} email${updated === 1 ? '' : 's'}.`;
                    if (extraEmails > 0) msg += `\n${extraEmails} extra email${extraEmails === 1 ? '' : 's'} dropped.`;
                    if (extraProfiles > 0) msg += `\n${extraProfiles} profile${extraProfiles === 1 ? '' : 's'} kept their existing email.`;
                    setDialog({ title: 'Distribution Complete', message: msg, confirmText: 'OK', onConfirm: () => setDialog(null) });
                  } catch (err) {
                    setDialog({ title: 'Error', message: `Failed to distribute emails: ${err}`, confirmText: 'OK', onConfirm: () => setDialog(null) });
                  }
                }}
                className="px-3 py-1.5 text-xs bg-eclipse-purple hover:bg-eclipse-purple-dark text-white rounded-lg transition-colors"
              >
                Distribute
              </button>
            </div>
          </div>
        </div>
      )}

      {/* Profile Modal */}
      {showModal && (
        <div className="fixed inset-0 bg-black/60 flex items-center justify-center z-50">
          <div className="bg-eclipse-bg-elevated rounded-2xl max-w-lg w-full border border-eclipse-border shadow-lg flex flex-col max-h-[85vh]">
            {/* Header */}
            <div className="flex justify-between items-center px-5 py-3 border-b border-eclipse-border shrink-0">
              <h2 className="text-sm font-semibold text-eclipse-text">
                {editingProfile ? 'Edit Profile' : 'Create Profile'}
              </h2>
              <button
                onClick={() => setShowModal(false)}
                className="text-eclipse-text-dim hover:text-eclipse-text transition-colors"
              >
                <X size={16} />
              </button>
            </div>

            {/* Scrollable Body */}
            <div className="overflow-y-auto px-5 py-4 space-y-4">
              {/* Profile Name */}
              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Profile Name
                </label>
                <input
                  type="text"
                  name="name"
                  value={formData.name}
                  onChange={handleInputChange}
                  className={inputClass}
                  placeholder="e.g., Home Address - Visa 1234"
                />
              </div>

              {/* Account Email (optional — used by "Match profile to account" task mode) */}
              <div>
                <label className="block text-xs font-medium text-eclipse-text-secondary mb-1">
                  Account Email <span className="text-eclipse-text-dim font-normal">(optional)</span>
                </label>
                <input
                  type="email"
                  name="email"
                  value={formData.email}
                  onChange={handleInputChange}
                  className={inputClass}
                  placeholder="name@icloud.com"
                />
                <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5">
                  Pair this profile with an account so "Match profile to account" task mode can auto-create tasks.
                </p>
              </div>

              {/* Master Address toggle */}
              <div>
                <label className="flex items-center gap-2 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={formData.isMasterAddress}
                    onChange={(e) => setFormData({...formData, isMasterAddress: e.target.checked})}
                    className="rounded"
                  />
                  <span className="text-xs text-eclipse-text font-medium">Master Address</span>
                </label>
                <p className="text-[0.6875rem] text-eclipse-text-dim mt-0.5 ml-5">
                  When checked, this profile's shipping address appears as a redirect option in checkout tasks ("Change Address on Submit").
                </p>
              </div>

              {/* Shipping Address */}
              <div>
                <h3 className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wider mb-3">Shipping Address</h3>
                <div className="grid grid-cols-2 gap-3">
                  <input
                    type="text"
                    name="shipFirstName"
                    value={formData.shipFirstName}
                    onChange={handleInputChange}
                    placeholder="First Name"
                    className={inputClass}
                  />
                  <input
                    type="text"
                    name="shipLastName"
                    value={formData.shipLastName}
                    onChange={handleInputChange}
                    placeholder="Last Name"
                    className={inputClass}
                  />
                  <input
                    type="text"
                    name="shipAddress1"
                    value={formData.shipAddress1}
                    onChange={handleInputChange}
                    placeholder="Address Line 1"
                    className={`col-span-2 ${inputClass}`}
                  />
                  <input
                    type="text"
                    name="shipAddress2"
                    value={formData.shipAddress2}
                    onChange={handleInputChange}
                    placeholder="Address Line 2 (Optional)"
                    className={`col-span-2 ${inputClass}`}
                  />
                  <input
                    type="text"
                    name="shipCity"
                    value={formData.shipCity}
                    onChange={handleInputChange}
                    placeholder="City"
                    className={inputClass}
                  />
                  <input
                    type="text"
                    name="shipState"
                    value={formData.shipState}
                    onChange={handleInputChange}
                    placeholder="State (e.g., NY)"
                    className={inputClass}
                  />
                  <input
                    type="text"
                    name="shipZip"
                    value={formData.shipZip}
                    onChange={handleInputChange}
                    placeholder="ZIP Code"
                    className={inputClass}
                  />
                  <input
                    type="text"
                    name="shipPhone"
                    value={formData.shipPhone}
                    onChange={handleInputChange}
                    placeholder="Phone"
                    className={inputClass}
                  />
                </div>
              </div>

              {/* Billing Address */}
              <div>
                <div className="flex justify-between items-center mb-3">
                  <h3 className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wider">Billing Address</h3>
                  <label className="flex items-center gap-2 cursor-pointer">
                    <input
                      type="checkbox"
                      checked={sameAsShipping}
                      onChange={(e) => setSameAsShipping(e.target.checked)}
                      className="w-3.5 h-3.5 text-eclipse-purple bg-eclipse-bg border-eclipse-border rounded focus:ring-eclipse-purple"
                    />
                    <span className="text-xs text-eclipse-text-secondary">Same as Shipping</span>
                  </label>
                </div>

                {!sameAsShipping && (
                  <div className="grid grid-cols-2 gap-3">
                    <input
                      type="text"
                      name="billFirstName"
                      value={formData.billFirstName}
                      onChange={handleInputChange}
                      placeholder="First Name"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      name="billLastName"
                      value={formData.billLastName}
                      onChange={handleInputChange}
                      placeholder="Last Name"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      name="billAddress1"
                      value={formData.billAddress1}
                      onChange={handleInputChange}
                      placeholder="Address Line 1"
                      className={`col-span-2 ${inputClass}`}
                    />
                    <input
                      type="text"
                      name="billAddress2"
                      value={formData.billAddress2}
                      onChange={handleInputChange}
                      placeholder="Address Line 2 (Optional)"
                      className={`col-span-2 ${inputClass}`}
                    />
                    <input
                      type="text"
                      name="billCity"
                      value={formData.billCity}
                      onChange={handleInputChange}
                      placeholder="City"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      name="billState"
                      value={formData.billState}
                      onChange={handleInputChange}
                      placeholder="State (e.g., NY)"
                      className={inputClass}
                    />
                    <input
                      type="text"
                      name="billZip"
                      value={formData.billZip}
                      onChange={handleInputChange}
                      placeholder="ZIP Code"
                      className={`col-span-2 ${inputClass}`}
                    />
                  </div>
                )}
              </div>

              {/* Payment Information */}
              <div>
                <h3 className="text-xs font-semibold text-eclipse-text-secondary uppercase tracking-wider mb-3">Payment Information</h3>
                <div className="grid grid-cols-2 gap-3">
                  <input
                    type="text"
                    name="cardNumber"
                    value={formData.cardNumber}
                    onChange={handleInputChange}
                    placeholder="Card Number"
                    className={`col-span-2 ${inputClass}`}
                    maxLength="19"
                  />
                  <input
                    type="text"
                    name="cardName"
                    value={formData.cardName}
                    onChange={handleInputChange}
                    placeholder="Name on Card"
                    className={`col-span-2 ${inputClass}`}
                  />
                  <input
                    type="text"
                    name="cardMonth"
                    value={formData.cardMonth}
                    onChange={handleInputChange}
                    placeholder="MM"
                    className={inputClass}
                    maxLength="2"
                  />
                  <input
                    type="text"
                    name="cardYear"
                    value={formData.cardYear}
                    onChange={handleInputChange}
                    placeholder="YYYY"
                    className={inputClass}
                    maxLength="4"
                  />
                  <input
                    type="text"
                    name="cardCVV"
                    value={formData.cardCVV}
                    onChange={handleInputChange}
                    placeholder="CVV"
                    className={inputClass}
                    maxLength="4"
                  />
                  <Select
                    name="cardType"
                    value={formData.cardType}
                    onChange={handleInputChange}
                    options={[
                      { value: 'visa', label: 'Visa' },
                      { value: 'mastercard', label: 'Mastercard' },
                      { value: 'amex', label: 'American Express' },
                      { value: 'discover', label: 'Discover' },
                    ]}
                  />
                </div>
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
                Save Profile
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
              <h2 className="text-sm font-semibold text-eclipse-text">Create Profile Group</h2>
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
                  placeholder="e.g., Nike, Supreme"
                  className={inputClass}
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

      {dialog && <ConfirmDialog title={dialog.title} message={dialog.message} confirmText={dialog.confirmText} variant={dialog.variant} onConfirm={dialog.onConfirm} onCancel={() => setDialog(null)} />}
    </div>
  );
}

export default Profiles;
