/** @type {import('tailwindcss').Config} */
export default {
  content: [
    "./index.html",
    "./src/**/*.{js,ts,jsx,tsx}",
  ],
  theme: {
    extend: {
      colors: {
        background: '#f8f7f4', // warm off-white
        surface:    '#ffffff', // pure white cards
        surfaceAlt: '#f1efe9', // subtle warm gray for alternating rows
        border:     '#e5e2da', // warm gray border
        primary:    '#2563eb', // blue - kept strong for key actions
        secondary:  '#7c3aed', // violet
        accent:     '#059669', // emerald green for positive amounts
        danger:     '#dc2626', // red for errors / withdrawals
        textMain:   '#1c1917', // near-black text
        textMuted:  '#78716c', // warm gray for secondary text
      },
      animation: {
        'fade-in': 'fadeIn 0.5s ease-out',
        'slide-up': 'slideUp 0.5s ease-out',
      },
      keyframes: {
        fadeIn: {
          '0%': { opacity: '0' },
          '100%': { opacity: '1' },
        },
        slideUp: {
          '0%': { opacity: '0', transform: 'translateY(10px)' },
          '100%': { opacity: '1', transform: 'translateY(0)' },
        }
      }
    },
  },
  plugins: [],
}
