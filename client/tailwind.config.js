/** @type {import('tailwindcss').Config} */
export default {
  content: [
    "./index.html",
    "./frontend/src/**/*.{js,ts,jsx,tsx}",
  ],
  theme: {
    extend: {
      fontFamily: {
        sans: ['Inter', '-apple-system', 'BlinkMacSystemFont', 'system-ui', 'sans-serif'],
        mono: ['DM Mono', 'ui-monospace', 'SFMono-Regular', 'monospace'],
      },
      colors: {
        'eclipse': {
          // Neutral dark backgrounds (OperationEXE style)
          'bg': '#0c0c0d',
          'bg-elevated': '#111113',
          'bg-card': '#18181b',

          // Borders
          'border': '#1e1e22',
          'border-light': '#2a2a30',

          // Primary accent (user-configurable via CSS vars)
          'purple': ({ opacityValue }) => {
            if (opacityValue !== undefined) {
              return `rgba(var(--color-accent-rgb), ${opacityValue})`
            }
            return `rgb(var(--color-accent-rgb))`
          },
          'purple-dark': 'var(--color-accent-dark)',
          'purple-light': 'var(--color-accent-light)',

          // Status Colors
          'success': '#10B981',
          'warning': '#F59E0B',
          'error': '#EF4444',
          'info': '#3B82F6',

          // Text
          'text': '#ededef',
          'text-secondary': '#888890',
          'text-dim': '#4a4a54',

          // Neutrals
          'slate': '#111113',
          'ghost': '#18181b',
        }
      },
      borderRadius: {
        'sm': '4px',
        DEFAULT: '6px',
        'md': '8px',
        'lg': '12px',
      },
      boxShadow: {
        'sm': '0 1px 2px 0 rgba(0, 0, 0, 0.2)',
        DEFAULT: '0 1px 3px 0 rgba(0, 0, 0, 0.3)',
        'md': '0 2px 6px -1px rgba(0, 0, 0, 0.3)',
        'lg': '0 4px 12px -2px rgba(0, 0, 0, 0.4)',
      },
    },
  },
  plugins: [],
}
