import { useEffect } from 'react';

interface Job {
  id: string;
  name: string;
}

declare function refreshQueue(): Promise<void>;
declare function reportFailure(error: unknown): void;

export function Queue({ jobs }: { jobs: Job[] }) {
  // expect-next: react-async-effect-callback
  useEffect(async () => {
    await refreshQueue();
  }, []);
  return (
    <ul>
      {jobs.map((job) => (
        // expect-next: react-list-missing-key
        <li>{job.name}</li>
      ))}
    </ul>
  );
}

export function KeyedQueue({ jobs }: { jobs: Job[] }) {
  // clean-next: react-async-effect-callback
  useEffect(() => {
    refreshQueue().catch(reportFailure);
  }, []);
  return (
    <ul>
      {jobs.map((job) => (
        // clean-next: react-list-missing-key
        <li key={job.id}>{job.name}</li>
      ))}
    </ul>
  );
}
