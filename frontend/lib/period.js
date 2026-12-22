// Month keys for the Done column's "completed in" grouping. Pure, so the
// board component and anything else that needs them share one definition.
export function periodKey(dateStr, by) {
  if (!dateStr) return "";
  return by === "month" ? String(dateStr).slice(0, 7) : String(dateStr).slice(0, 4);
}

export function periodLabel(key, by) {
  if (!key) return "";
  if (by !== "month") return key;
  const [y, m] = key.split("-");
  const name = ["January", "February", "March", "April", "May", "June",
    "July", "August", "September", "October", "November", "December"][Number(m) - 1] || m;
  return `${name} ${y}`;
}
