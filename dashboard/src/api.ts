import { useEffect } from 'react';
import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import type { components } from './schema.ts';

type S = components['schemas'];
export type Me = S['Me'];
export type Overview = S['Overview'];
export type Node = S['Node'];
export type NodePolicy = S['NodePolicy'];
export type Metric = S['Metric'];
export type Job = S['Job'];
export type NewJob = S['NewJob'];
export type Stage = S['Stage'];
export type Task = S['Task'];
export type TaskDetail = S['TaskDetail'];
export type Attempt = S['Attempt'];
export type Results = S['Results'];
export type Stats = S['Stats'];
export type ModelInfo = S['ModelInfo'];
export type QueueEntry = S['QueueEntry'];
export type Workload = S['Workload'];
export type Definition = S['Definition'];
export type Enrollment = S['Enrollment'];
export type EnrollmentToken = S['EnrollmentToken'];
export type Notification = S['Notification'];
export type AuditEntry = S['AuditEntry'];
export type User = S['User'];
export type ApiToken = S['ApiToken'];
export type SignInMethods = S['SignInMethods'];

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
  ) {
    super(message);
  }
}

/** Calls the REST API. The path is below /api/v1. */
export async function call<T = void>(method: string, path: string, body?: unknown): Promise<T> {
  let res: Response;
  try {
    res = await fetch('/api/v1' + path, {
      method,
      headers: { 'X-Requested-With': 'console', ...(body === undefined ? {} : { 'Content-Type': 'application/json' }) },
      ...(body === undefined ? {} : { body: JSON.stringify(body) }),
    });
  } catch {
    throw new ApiError(0, 'offline', 'offline');
  }
  if (!res.ok) {
    const p = (await res.json().catch(() => ({}))) as { code?: string; detail?: string };
    throw new ApiError(res.status, p.code ?? 'error', p.detail ?? res.statusText);
  }
  return (res.status === 204 ? undefined : await res.json()) as T;
}

/**
 * Reads something. The first part of the path is the topic: a change event of that topic refreshes it. Everything is
 * read again now and then too, because measurements have no event of their own.
 */
export function useGet<T>(path: string | null, every = 10_000) {
  return useQuery<T, ApiError>({
    queryKey: [path?.split(/[/?]/)[1] ?? '', path],
    queryFn: () => call<T>('GET', path!),
    enabled: path !== null,
    refetchInterval: every,
    placeholderData: (old) => old, // a new filter keeps the old picture until the new one is there
  });
}

export const useList = <T,>(path: string | null, every?: number) => {
  const q = useGet<{ items: T[] }>(path, every);
  return { ...q, items: q.data?.items };
};

/** Changes something and then refreshes everything on the page. */
export function useAct<A = void, T = unknown>(fn: (a: A) => Promise<T>, done?: (r: T, a: A) => void) {
  const client = useQueryClient();
  return useMutation<T, ApiError, A>({
    mutationFn: fn,
    onSuccess: async (r, a) => {
      await client.invalidateQueries();
      done?.(r, a);
    },
  });
}

// The topics of the change events and the parts of the API that they concern.
const concerns: Record<string, string[]> = {
  jobs: ['jobs', 'overview', 'attempts', 'stats', 'tasks'],
  queue: ['queue', 'overview'],
  nodes: ['nodes', 'overview', 'models', 'cluster'],
  enrollments: ['enrollment', 'overview'],
  notifications: ['notifications', 'overview'],
  workloads: ['workloads'],
  session: ['me'], // it has ended
};

export function refresh(client: QueryClient, topics: string[]) {
  for (const part of new Set(topics.flatMap((t) => concerns[t] ?? []))) void client.invalidateQueries({ queryKey: [part] });
}

/** Keeps the page up to date while it is open. */
export function useLive(on: boolean) {
  const client = useQueryClient();
  useEffect(() => {
    if (!on) return;
    const source = new EventSource('/api/v1/events');
    source.addEventListener('change', (e) => refresh(client, (JSON.parse((e as MessageEvent<string>).data) as { topics: string[] }).topics));
    return () => source.close();
  }, [client, on]);
}
