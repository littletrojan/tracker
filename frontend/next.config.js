/** @type {import('next').NextConfig} */
module.exports = {
  // Static SPA — no Node server in production; the Go binary embeds ./out.
  output: 'export',
  images: { unoptimized: true },
  trailingSlash: true,
};
