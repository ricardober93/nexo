import { isPendingStatus } from "./pendingStatus";

const PENDING_LABELS: Record<string, string> = {
  PROCESSING: "Pendiente de resolucion",
  UNKNOWN: "Resultado incierto; pendiente de resolucion",
};

const DEFINITIVE_STYLES: Record<string, string> = {
  CAPTURED: "border-emerald-300 bg-emerald-50 text-emerald-900",
  AUTHORIZED: "border-sky-300 bg-sky-50 text-sky-900",
  CREATED: "border-slate-300 bg-slate-100 text-slate-800",
  FAILED: "border-rose-300 bg-rose-50 text-rose-900",
  CANCELED: "border-slate-300 bg-slate-100 text-slate-700",
  PARTIALLY_REFUNDED: "border-violet-300 bg-violet-50 text-violet-900",
  REFUNDED: "border-violet-300 bg-violet-50 text-violet-900",
};

export function PendingStatusBadge({ status }: { status: string }) {
  const pending = isPendingStatus(status);
  const pendingStyle =
    status === "UNKNOWN"
      ? "border-amber-500 bg-amber-100 text-amber-950"
      : "border-amber-400 bg-amber-50 text-amber-900";
  const style = pending
    ? pendingStyle
    : (DEFINITIVE_STYLES[status] ?? "border-slate-300 bg-slate-100 text-slate-800");
  const label = PENDING_LABELS[status];

  return (
    <span
      data-status-kind={pending ? "pending" : "definitive"}
      data-status={status}
      title={label}
      className={`inline-flex items-center gap-1 rounded-full border px-2.5 py-0.5 text-xs font-semibold ${style}`}
    >
      <span>{status}</span>
      {label ? (
        <span className="font-normal">
          · {status === "UNKNOWN" ? "Incierto" : "Pendiente"}
        </span>
      ) : null}
    </span>
  );
}
