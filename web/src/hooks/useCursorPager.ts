import { useState } from "react";

export function useCursorPager() {
  const [cursor, setCursor] = useState<string | undefined>(undefined);
  const [stack, setStack] = useState<string[]>([]);

  function next(nextCursor?: string) {
    if (!nextCursor) {
      return;
    }
    setStack((current) => [...current, cursor ?? ""]);
    setCursor(nextCursor);
  }

  function previous() {
    if (stack.length === 0) {
      return;
    }
    const copy = [...stack];
    const target = copy.pop() ?? "";
    setStack(copy);
    setCursor(target || undefined);
  }

  function reset() {
    setStack([]);
    setCursor(undefined);
  }

  return {
    cursor,
    hasPrevious: stack.length > 0,
    next,
    previous,
    reset,
  };
}
