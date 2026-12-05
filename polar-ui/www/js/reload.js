// Reloads the page as soon as one of its files changes on the device.
async function versionOf(files) {
  const replies = await Promise.all(files.map((file) => fetch(file, { method: "HEAD", cache: "no-store" })));
  return replies.map((r) => `${r.headers.get("last-modified")} ${r.headers.get("content-length")}`).join("|");
}

export function reloadOnChange(files) {
  let first = null;
  setInterval(async () => {
    try {
      const current = await versionOf(files);
      first ??= current;
      if (current !== first) location.reload();
    } catch (error) {
      console.warn("update check failed", error);
    }
  }, 2000);
}
