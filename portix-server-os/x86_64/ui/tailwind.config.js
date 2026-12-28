/** @type {import('tailwindcss').Config} */
export default {
  darkMode: 'class',
  content: ['./index.html', './src/**/*.{ts,tsx}'],
  theme: {
    extend: {
      fontFamily: {
        sans: ['Inter', 'ui-sans-serif', 'system-ui', 'sans-serif'],
        mono: ['JetBrains Mono', 'ui-monospace', 'SFMono-Regular', 'monospace'],
      },
      colors: {
        canvas: 'var(--bg-canvas)',
        rail: 'var(--bg-rail)',
        card: 'var(--bg-card)',
        elevated: 'var(--bg-elevated)',
        line: 'var(--border-hairline)',
        linesub: 'var(--border-subtle)',
        ink: 'var(--text-primary)',
        muted: 'var(--text-secondary)',
        dim: 'var(--text-muted)',
        cobalt: '#3B82F6',
        ok: '#22C55E',
        warn: '#F59E0B',
        bad: '#EF4444',
      },
    },
  },
  plugins: [],
};
