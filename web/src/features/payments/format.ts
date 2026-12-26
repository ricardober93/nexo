import type { Money } from "../../api/client";

export function formatMoney(money: Money): string {
  const major = money.minorUnits / 100;
  try {
    return new Intl.NumberFormat("es-ES", {
      style: "currency",
      currency: money.currency,
    }).format(major);
  } catch {
    return `${major.toFixed(2)} ${money.currency}`;
  }
}

export function formatDateTime(value: string | undefined): string {
  if (!value) {
    return "—";
  }
  const date = new Date(value);
  if (Number.isNaN(date.getTime())) {
    return value;
  }
  return new Intl.DateTimeFormat("es-ES", {
    dateStyle: "medium",
    timeStyle: "medium",
    timeZone: "UTC",
  }).format(date);
}
