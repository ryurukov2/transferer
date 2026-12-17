export function formatBytes(bytes) {
  if (!(bytes >= 1)) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let i = Math.min(Math.floor(Math.log(bytes) / Math.log(1024)), units.length - 1);
  // 1023.97 KB would round to "1024 KB": show it as the next unit instead
  if (i < units.length - 1 && Math.round(bytes / 1024 ** i) >= 1024) i += 1;
  const value = bytes / 1024 ** i;
  return `${value.toFixed(i === 0 || value >= 100 ? 0 : 1)} ${units[i]}`;
}

/** Wails rejects bound-method promises with a plain string; normalise to a message. */
export function errorMessage(err) {
  return typeof err === "string" ? err : err?.message ?? "Something went wrong";
}
