import type { Config } from "tailwindcss";

const config: Config = {
  content: [
    "./src/pages/**/*.{js,ts,jsx,tsx,mdx}",
    "./src/components/**/*.{js,ts,jsx,tsx,mdx}",
    "./src/app/**/*.{js,ts,jsx,tsx,mdx}",
  ],
  theme: {
    extend: {
      colors: {
        canvas: "#FAF7F4",
        cream: "#F6F1EB",
        stonewarm: "#EFECE8",
        blush: "#FBE9E9",
        ink: "#1C1917",
        muted: "#57534E",
        line: "#DDD6CE",
        fieldline: "#8C827A",
        crimson: {
          DEFAULT: "#9E1B20",
          dark: "#7A1216",
          deep: "#6E0F13",
          soft: "#BA292E",
        },
      },
    },
  },
  plugins: [],
};

export default config;
