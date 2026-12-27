import type { NextConfig } from "next";

const isNetlify = process.env.NETLIFY === "true";
const explicitInternalApiUrl = (process.env.INTERNAL_API_URL || "").replace(/\/+$/, "");
const internalApiUrl = explicitInternalApiUrl || (!isNetlify ? "http://api:8080" : "");
const proxyTimeoutMs = Number(process.env.API_PROXY_TIMEOUT_MS || "60000");

const nextConfig: NextConfig = isNetlify
  ? {
      output: "export",
      trailingSlash: true,
      images: {
        unoptimized: true,
      },
      poweredByHeader: false,
    }
  : {
      output: "standalone",
      poweredByHeader: false,
      experimental: {
        proxyTimeout: Number.isFinite(proxyTimeoutMs) && proxyTimeoutMs > 0 ? proxyTimeoutMs : 60000,
      },
      async headers() {
        return [
          {
            source: "/images/:path*",
            headers: [
              {
                key: "Cache-Control",
                value: "public, max-age=31536000, immutable",
              },
            ],
          },
        ];
      },
      async rewrites() {
        if (!internalApiUrl) {
          return [];
        }
        return [
          {
            source: "/api/:path*",
            destination: `${internalApiUrl}/api/:path*`,
          },
        ];
      },
    };

export default nextConfig;
