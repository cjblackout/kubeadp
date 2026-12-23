import React from 'react';
import { Link } from 'react-router-dom';
import type { Agent } from '../api/client';
import { inheritedLabel } from '../utils/templates';

/** The template of an agent and every value the agent does not set itself. */
export default function AgentTemplateCard({ agent }: { agent: Agent }) {
  const inherited = agent.inherited ?? [];
  if (!agent.templateRef && inherited.length === 0) return null;
  const problem = agent.conditions?.find((c) => c.type === 'TemplateValid' && c.status === 'False');
  const groups = [
    { from: 'template', title: 'From the Template' },
    { from: 'platform', title: 'Platform Defaults' },
  ].map((g) => ({ ...g, values: inherited.filter((v) => v.from === g.from) }));

  return (
    <div data-testid="agent-template">
      <h3 className="text-xs font-display font-semibold text-stone-500 uppercase tracking-wider mb-3">
        Template
      </h3>
      <div className="bg-white border border-stone-200 rounded-lg px-4 py-3 space-y-3">
        {agent.templateRef ? (
          <Link
            to={`/templates/${agent.namespace}/${agent.templateRef.name}`}
            className="text-sm font-medium text-primary-600 hover:text-primary-700 break-words"
          >
            {agent.templateRef.name}
          </Link>
        ) : (
          <p className="text-sm text-stone-500">This agent uses no template.</p>
        )}
        {problem && (
          <p role="alert" className="text-sm text-red-600 break-words">
            {problem.message} The agent keeps running with its previous settings until this is fixed.
          </p>
        )}
        {!problem &&
          groups.map(
            (g) =>
              g.values.length > 0 && (
                <div key={g.from}>
                  <p className="text-xs text-stone-500 mb-1.5">{g.title}</p>
                  <ul className="flex flex-wrap gap-1.5">
                    {g.values.map((v) => (
                      <li
                        key={v.field}
                        title={v.field}
                        className="px-2 py-0.5 rounded-md bg-stone-100 text-xs text-stone-700 break-all"
                      >
                        {inheritedLabel(v.field)}
                      </li>
                    ))}
                  </ul>
                </div>
              ),
          )}
      </div>
    </div>
  );
}
