# svst lab: headless WebRTC reference client (Chromium + JsSIP, driven by Playwright, run with Bun).
# The Playwright image version must match the "playwright" package version in package.json.
FROM mcr.microsoft.com/playwright:v1.66.1-noble

COPY --from=oven/bun:1.5.0 /usr/local/bin/bun /usr/local/bin/bun

WORKDIR /app
COPY package.json ./
RUN bun install --production
COPY src ./src
RUN bun run build

ENTRYPOINT ["bun", "src/webrtc-test.ts"]
