# Eclipse GUI - Feature Overview

## Design Philosophy

Eclipse features a modern, sleek dark theme inspired by professional automation tools. The UI uses a deep black background (#0a0a0f) with indigo/purple accents (#6366f1) for a stealthy, premium look.

## Color Palette

- **Primary Dark**: `#0a0a0f` - Main background
- **Darker**: `#05050a` - Sidebar background
- **Card**: `#13131a` - Card/panel backgrounds
- **Border**: `#1f1f28` - Subtle borders
- **Accent**: `#6366f1` - Primary accent (indigo)
- **Success**: `#22c55e` - Green for active/success states
- **Warning**: `#eab308` - Yellow for warnings
- **Error**: `#ef4444` - Red for errors

## Page-by-Page Features

### 1. Dashboard
**Purpose**: Overview of all automation activity

**Features**:
- **Stats Cards**:
  - Active Tasks count with trend indicator
  - Total Checkouts with weekly comparison
  - Success Rate percentage
  - Pending tasks counter

- **Checkout Overview Chart**:
  - 7-day area chart showing checkout activity
  - Gradient fill for visual appeal
  - Hover tooltips for exact values

- **Quick Stats Panel**:
  - Total Products monitored
  - Active Monitors count
  - Average Response Time

- **Recent Checkouts Table**:
  - Product name and retailer
  - Price and date
  - Success/Failed status badges
  - Product icons

**Visual Elements**:
- Gradient stat cards with icons
- Smooth animations on load
- Color-coded status indicators

---

### 2. Tasks
**Purpose**: Manage task groups and individual tasks

**Features**:
- **Task Groups Grid**:
  - Visual cards for each group (Nike, PlayStation, etc.)
  - Emoji icons for easy identification
  - Task count and status
  - Click to select and view details

- **Group Details**:
  - Running/Waiting/Idle task counts
  - Bulk actions (Start All, Stop All)
  - Add new task button

- **Tasks Table**:
  - Product, Size, Account columns
  - Proxy type assignment
  - Real-time status (running/waiting/idle)
  - Individual task actions (Edit, Copy, Delete)

- **Interactive Elements**:
  - Selected group highlights with border
  - Status badges with colors
  - Action buttons on each row

**Visual Elements**:
- Large emoji icons for groups
- Color-coded status badges
- Hover effects on tables
- Border accent on selected group

---

### 3. Accounts
**Purpose**: Manage checkout accounts across retailers

**Features**:
- **Stats Overview**:
  - Total Accounts
  - Active count (green)
  - Inactive count (yellow)
  - Banned count (red)

- **Search & Filter**:
  - Real-time search by email
  - Filter by status (All/Active/Inactive/Banned)
  - Filter by retailer

- **Accounts Table**:
  - Checkbox for bulk selection
  - Email with status icon
  - Masked password field
  - Retailer assignment
  - Status badge
  - Last used timestamp
  - Edit and Delete actions

- **Bulk Operations**:
  - Import from CSV/TXT
  - Export selected accounts
  - Add single account

**Visual Elements**:
- Icon indicators (checkmark/x) for status
- Color-coded status badges
- Search icon in input field
- Hover effects on rows

---

### 4. Proxies
**Purpose**: Manage proxy servers by type

**Features**:
- **Proxy Groups**:
  - Residential (50 proxies, 47 active)
  - Datacenter (30 proxies, 28 active)
  - ISP (20 proxies, 20 active)
  - Mobile (15 proxies, 12 active)

- **Stats Cards**:
  - Active Proxies count (green)
  - Average Speed in ms (accent color)
  - Success Rate percentage (purple)

- **Group Selection**:
  - Click to view specific proxy type
  - Active count with pulsing indicator

- **Proxies Table**:
  - IP Address (monospace font)
  - Port number
  - Username
  - Location (country code + city)
  - Speed with color coding:
    - Green: < 100ms
    - Yellow: 100-200ms
    - Red: > 200ms
  - Status with WiFi icon
  - Test and Delete actions

- **Bulk Actions**:
  - Test All proxies
  - Import proxy list
  - Add single proxy

**Visual Elements**:
- WiFi icon in group cards
- Pulsing active indicator
- Color-coded speed values
- Monospace font for IPs

---

### 5. Harvesters
**Purpose**: Manage captcha and token harvesters

**Features**:
- **Stats Row**:
  - Total Tokens collected
  - Active Harvesters count
  - Average Rate (tokens/min)

- **Harvester Cards**:
  - Chrome icon
  - Harvester name and type
  - Token count in large font
  - Current rate display
  - Status badge
  - Start/Stop/Refresh/Delete actions

- **Recent Tokens Table**:
  - Token preview (truncated)
  - Type (reCAPTCHA v2, v3, hCaptcha)
  - Source harvester
  - Time ago timestamp
  - Copy button for quick use

- **Interactive Controls**:
  - Individual harvester controls
  - Create new harvester
  - Refresh token list

**Visual Elements**:
- Large emoji/icon for harvesters
- Split stat display (tokens/rate)
- Key icon for tokens
- Monospace font for token strings

---

### 6. Settings
**Purpose**: Configure application preferences

**Tabs**:

**General**:
- Auto-start tasks on launch (toggle)
- Task retry attempts (number input)
- Default task delay (number input)
- Enable webhooks (toggle)
- Discord webhook URL
- Slack webhook URL

**Notifications**:
- Success notifications (toggle)
- Error notifications (toggle)
- Sound alerts (toggle)
- Desktop notifications (toggle)

**Security**:
- Encrypt stored data (toggle)
- Auto-lock on idle (toggle)
- Require password on launch (toggle)
- Change password form

**Appearance**:
- Theme selector (Dark/Light/Auto)
- Accent color picker (4 color options)
- Compact mode toggle
- Show animations toggle

**Advanced**:
- Debug mode (toggle)
- Hardware acceleration (toggle)
- Auto-update (toggle)
- Log level dropdown
- Export/Import/Clear data buttons

**Visual Elements**:
- Sidebar tab navigation
- Custom toggle switches
- Color picker circles
- Grouped settings cards
- Destructive action styling (red)

---

## Global UI Elements

### Sidebar
- Eclipse logo with gradient
- App version number
- Navigation items with icons
- Active state highlighting (accent color)
- User profile section at bottom
- Online status indicator

### Header
- Current page title
- Real-time date and time
- Connection status badge
- Running tasks counter
- Gradient background

### Common Components
- **Buttons**:
  - Primary: Accent color with shadow
  - Secondary: Dark with border
  - Destructive: Red
  - Hover effects on all

- **Tables**:
  - Sticky headers
  - Alternating row hover
  - Border separators
  - Action icons on right

- **Badges**:
  - Success: Green with bg
  - Warning: Yellow with bg
  - Error: Red with bg
  - Inactive: Gray

- **Cards**:
  - Dark background
  - Subtle border
  - Rounded corners (12px)
  - Hover border glow

### Animations
- Page transitions (slide in)
- Hover effects (scale/glow)
- Pulsing indicators
- Smooth color transitions

## Responsive Design

The UI is responsive and works on different screen sizes:
- Large screens (1920px+): Full 4-column layouts
- Medium screens (1200-1920px): 2-3 column layouts
- Small screens (<1200px): Stacked single column

## Accessibility

- High contrast text
- Clear focus states
- Icon + text labels
- Readable font sizes
- Semantic HTML structure

## Future Enhancements

Consider adding:
- Real-time task logs
- Analytics/charts page
- Profile management
- Webhook testing
- Batch task creation
- Task templates
- Export reports
- Dark/light theme toggle functionality
- Keyboard shortcuts

---

**Note**: All the data shown is currently mock data. The backend developer will need to connect their Go logic to populate real data and handle actions.
