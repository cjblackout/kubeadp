import React from 'react';
import { Link, useLocation } from 'react-router-dom';

function NotFoundPage() {
  const location = useLocation();

  return (
    <div className="animate-fade-in flex items-center justify-center min-h-[60vh]">
      <div className="text-center max-w-md">
        <p className="text-6xl font-display font-bold text-stone-200">404</p>
        <h1 className="mt-4 font-display text-xl font-semibold text-stone-800">Page Not Found</h1>
        <p className="mt-2 text-sm text-stone-500">
          The path <code className="bg-stone-100 px-2 py-0.5 rounded text-stone-600 font-mono text-xs">{location.pathname}</code> does not exist.
        </p>
        <Link
          to="/"
          className="mt-6 inline-flex items-center text-sm font-medium text-primary-600 hover:text-primary-700 underline underline-offset-2 transition-colors"
        >
          Dashboard
        </Link>
      </div>
    </div>
  );
}

export default NotFoundPage;
