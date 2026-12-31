import React, { useEffect } from 'react';
import { Navigate, useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import api from '../api/client';

/**
 * Sessions no longer have a global page: everything lives on the owning
 * Agent's page. These routes only translate old URLs to the new locations:
 *
 *   /sessions                                   -> /agents
 *   /sessions/create?namespace=X&agent=Y        -> /agents/X/Y?create=1
 *   /sessions/:namespace/:name                  -> /agents/<ns>/<agent>?session=<name>
 */
export default function SessionsRedirectPage() {
  const { namespace, name } = useParams<{ namespace: string; name: string }>();
  const [params] = useSearchParams();
  const navigate = useNavigate();

  const createNamespace = params.get('namespace');
  const createAgent = params.get('agent');

  const needsLookup = !!namespace && !!name && !(createNamespace && createAgent);
  const { data, isLoading, error } = useQuery({
    queryKey: ['agentsession', namespace, name],
    queryFn: () => api.getAgentSession(namespace!, name!),
    enabled: needsLookup,
  });

  useEffect(() => {
    if (!needsLookup) return;
    if (error) navigate('/agents', { replace: true });
    else if (data?.agentName) navigate(`/agents/${namespace}/${data.agentName}?session=${name}`, { replace: true });
  }, [needsLookup, error, data, namespace, name, navigate]);

  if (createNamespace && createAgent) {
    return <Navigate to={`/agents/${createNamespace}/${createAgent}?create=1`} replace />;
  }

  if (!needsLookup) {
    return <Navigate to="/agents" replace />;
  }

  if (isLoading || !data?.agentName) {
    return (
      <div className="p-10 text-center text-sm text-stone-500">
        Loading…
      </div>
    );
  }

  return <Navigate to={`/agents/${namespace}/${data.agentName}?session=${name}`} replace />;
}
