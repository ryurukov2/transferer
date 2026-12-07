/** @type {import('tailwindcss').Config} */
export default {
  content: [
    "./src/**/*.{js,jsx,ts,tsx}",
  ],
  theme: {
    extend: {
      // Desktop layout from the window's minimum width (720px in main.go); phones stack below it.
      screens: { md: "720px" },
    },
  },
  plugins: [],
}

