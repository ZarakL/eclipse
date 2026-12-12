# License Reset Detection - Testing Guide

## Overview

This guide explains how to test that license reset detection is working correctly.

## What Was Fixed

### 1. Compilation Bug Fixed
**File**: `internal/hub/handler.go:127`
- **Before**: `MemberID: licenseStatus.MemberID` (undefined variable)
- **After**: `MemberID: checkStatus.MemberID` (correct variable)

### 2. Enhanced Logging Added
**Files**: `internal/auth/whop.go`, `internal/hub/handler.go`

Added detailed logging to track:
- Metadata state (empty vs. populated)
- Hardware ID extraction results
- Reset detection triggers
- Bind vs. validation decisions

## Understanding the Logic

### When Metadata is Empty (`{}`)

Based on test results, when a license is reset on Whop:
- `GET /memberships/{key}` returns: `"metadata": {}`
- `POST /validate_license` can bind new metadata

### Server Authentication Flow

```
Client connects with license key
        ↓
Server calls CheckLicense() [GET endpoint]
        ↓
    ┌─────────────────────────────────────┐
    │ Does metadata contain hardware_id?  │
    └─────────────────────────────────────┘
           NO ↓              YES ↓
    ┌──────────────┐    ┌──────────────┐
    │ Empty = {}   │    │ Has HWID     │
    │ RESET or     │    │ Check match  │
    │ FIRST TIME   │    └──────────────┘
    └──────────────┘          ↓
           ↓            Match? → ✅ VALID
    ┌──────────────────────┐
    │  is_saved_key?       │  Mismatch? → ❌ DIFFERENT PC
    └──────────────────────┘
      TRUE ↓     FALSE ↓
    ┌──────┐   ┌──────────┐
    │REJECT│   │  BIND    │
    │RESET │   │ NEW HWID │
    └──────┘   └──────────┘
```

## Critical Client Requirement

**The client MUST send `is_saved_key: true` when using a stored license!**

### Auth Message Format

```json
{
  "type": "auth",
  "license_key": "Z-xxxxx...",
  "data": {
    "hardware_id": "abc123...",
    "is_saved_key": true     // ← CRITICAL!
  }
}
```

### Why is_saved_key Matters

| Scenario | is_saved_key | Metadata | Server Action |
|----------|--------------|----------|---------------|
| User enters key for first time | `false` | `{}` | ✅ Bind to hardware |
| User enters key (already bound) | `false` | `{hwid}` | ✅ Validate (if match) |
| Saved key after reset | **`true`** | `{}` | ❌ **Reject** (prompt re-entry) |
| Saved key (normal use) | `true` | `{hwid}` | ✅ Validate (if match) |

## Testing Steps

### Step 1: Test API Behavior

```bash
cd eclipse-server

# Test BEFORE reset
go run cmd/test-whop/main.go Z-YOUR-LICENSE-KEY

# Expected output:
# TEST 1 (GET): metadata contains hardware_id
# TEST 2 (POST): metadata contains hardware_id

# Now reset the license on Whop dashboard
# Then test AFTER reset

go run cmd/test-whop/main.go Z-YOUR-LICENSE-KEY

# Expected output:
# TEST 1 (GET): metadata: {} (empty)
# TEST 2 (POST): metadata: {hardware_id: test-hardware-id-12345}
```

### Step 2: Test Server Logic

```bash
cd eclipse-server

# Run reset detection test
go run cmd/test-reset-detection/main.go Z-YOUR-LICENSE-KEY

# This will show:
# - Whether CheckLicense detects empty metadata
# - What status code is returned
# - Whether reset_required is triggered
```

### Step 3: Test Full Server Flow

```bash
cd eclipse-server

# Build and run server
go build -o eclipse-server.exe cmd/server/main.go
./eclipse-server.exe

# Watch the logs when your client connects
```

Expected log output for **reset license with saved key**:

```
🔍 Checking license for hardware_id=abc12345..., is_saved_key=true
[CheckLicense] Metadata is empty: map[]
📋 CheckLicense result: status=reset_required, code=400, valid=false
⚠️  License reset detected (saved key with empty metadata)
```

Expected log output for **first activation**:

```
🔍 Checking license for hardware_id=abc12345..., is_saved_key=false
[CheckLicense] Metadata is empty: map[]
📋 CheckLicense result: status=reset_required, code=400, valid=false
✨ First activation - binding license to hardware
[BindLicense] Response metadata: map[hardware_id:abc12345...], hardware_id: ok=true, value="abc12345..."
[BindLicense] SUCCESS: License bound to hardware_id=abc12345...
✅ License validated: mem_xxxxx
```

## Troubleshooting

### Issue: "License validated" after reset

**Symptom**: Server logs show `✅ License validated` even after resetting license

**Possible causes**:
1. Client is not sending `is_saved_key: true`
2. License was not actually reset on Whop (verify with test-whop script)
3. Previous version of server is still running

**How to diagnose**:

Check the logs for:
```
[CheckLicense] Metadata: map[hardware_id:xxxxx]
```

If you see this after a reset, the license wasn't actually reset. Verify on Whop dashboard.

### Issue: "Metadata missing from Whop response"

**Symptom**: After BindLicense, server returns metadata_missing error

**Possible cause**: Whop API changed behavior

**How to diagnose**:

Run the test-whop script and check what POST /validate_license returns.

## Client Implementation Checklist

If you're implementing a client, make sure to:

- [ ] Store license key after successful first activation
- [ ] Set `is_saved_key: false` when user manually enters a key
- [ ] Set `is_saved_key: true` when using a stored key
- [ ] Handle `status_code: 400` with `status: "reset_required"`
- [ ] Prompt user to re-enter license when reset is detected
- [ ] Clear stored license key when reset is detected

## Files Modified

| File | Changes |
|------|---------|
| `internal/hub/handler.go:127` | Fixed undefined variable bug |
| `internal/hub/handler.go:77` | Added CheckLicense result logging |
| `internal/auth/whop.go:98-106` | Added metadata state logging |
| `internal/auth/whop.go:206-230` | Added BindLicense result logging |
| `cmd/test-whop/main.go` | Created (API testing tool) |
| `cmd/test-reset-detection/main.go` | Created (logic testing tool) |

## Next Steps

1. Verify client code sends `is_saved_key` correctly
2. Test with real client after server restart
3. Monitor logs to confirm reset detection works
4. Remove debug logging once confirmed working (optional)
