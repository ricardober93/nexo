export function isPendingStatus(status: string): boolean {
  return status === "PROCESSING" || status === "UNKNOWN";
}
