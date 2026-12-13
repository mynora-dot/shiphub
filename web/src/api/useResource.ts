import { useCallback, useEffect, useState } from 'react';
import { errorText } from './client';

interface Result<T> {
  key: string;
  data?: T;
  error?: string;
  loading: boolean;
}

// Cancel reads when their selection changes. Keep previously loaded data during refreshes of the same selection.
export function useResource<T>(key: string | null, load: (signal: AbortSignal) => Promise<T>) {
  const [result, setResult] = useState<Result<T>>();
  const [revision, setRevision] = useState(0);
  const reload = useCallback(() => setRevision((value) => value + 1), []);
  useEffect(() => {
    if (key === null) return;
    const controller = new AbortController();
    setResult((previous) => ({ key, data: previous?.key === key ? previous.data : undefined, loading: true }));
    load(controller.signal).then((data) => {
      if (!controller.signal.aborted) setResult({ key, data, loading: false });
    }).catch((error) => {
      if (!controller.signal.aborted) {
        setResult((previous) => ({ key, data: previous?.key === key ? previous.data : undefined, error: errorText(error), loading: false }));
      }
    });
    return () => controller.abort();
  }, [key, load, revision]);
  const current = result?.key === key ? result : undefined;
  return { data: current?.data, error: current?.error, loading: key !== null && (current?.loading ?? true), reload };
}
