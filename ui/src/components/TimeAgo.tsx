import { useState, useEffect } from 'react';
import { formatAge, formatRelativeTime, formatFullTime } from '../utils/time';

interface TimeAgoProps {
  date: string | Date;
  className?: string;
  /** The value stands under the label Age: "2 weeks", not "2 weeks ago". */
  age?: boolean;
}

function TimeAgo({ date, className, age = false }: TimeAgoProps) {
  const [, setTick] = useState(0);

  // Re-render periodically to keep the relative time fresh
  useEffect(() => {
    const interval = setInterval(() => setTick((t) => t + 1), 30000);
    return () => clearInterval(interval);
  }, []);

  return (
    <span className={className} title={formatFullTime(date)}>
      {age ? formatAge(date) : formatRelativeTime(date)}
    </span>
  );
}

export default TimeAgo;
