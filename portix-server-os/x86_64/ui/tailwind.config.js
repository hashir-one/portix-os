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
        elevated: 'rgb(var(--bg-elevated-rgb) / <alpha-value>)',
        line: 'var(--border-hairline)',
        linesub: 'var(--border-subtle)',
        ink: 'var(--text-primary)',
        muted: 'var(--text-secondary)',
        dim: 'var(--text-muted)',
        cobalt: 'rgb(var(--accent-cobalt-rgb) / <alpha-value>)',
        ok: 'rgb(var(--accent-ok-rgb) / <alpha-value>)',
        warn: 'rgb(var(--accent-warn-rgb) / <alpha-value>)',
        bad: 'rgb(var(--accent-bad-rgb) / <alpha-value>)',
      },
    },
  },
  plugins: [],
};
