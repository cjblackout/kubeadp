import React, { useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { api, Project } from '../api/client'
import { useNamespace } from '../contexts/NamespaceContext'

export const ProjectsPage: React.FC = () => {
  const { namespace } = useNamespace()
  const [projects, setProjects] = useState<Project[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const load = async () => {
    setLoading(true)
    setError(null)
    try {
      const res = await api.listProjects(namespace)
      setProjects(res.projects ?? [])
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load projects')
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void load()
  }, [namespace])

  const handleDelete = async (projectName: string) => {
    try {
      await api.deleteProject(namespace, projectName)
      await load()
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete project')
    }
  }

  return (
    <div className="space-y-6 animate-fade-in">
      <div>
        <h1 className="font-display text-2xl font-bold text-stone-900 tracking-tight">Projects</h1>
        <p className="mt-1 text-sm text-stone-500">
          Named collections of repositories, contexts and credentials
        </p>
      </div>

      <div className="flex justify-end">
        <Link
          to="/projects/create"
          className="inline-flex items-center gap-1.5 px-4 py-2.5 text-sm font-medium text-white bg-primary-600 rounded-lg hover:bg-primary-700 transition-colors shadow-sm"
        >
          <svg className="w-4 h-4" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2">
            <path d="M12 5v14M5 12h14" strokeLinecap="round" />
          </svg>
          Create Project
        </Link>
      </div>

      {error && (
        <div className="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive">
          {error}
        </div>
      )}

      {loading ? (
        <div className="text-sm text-muted-foreground">Loading projects...</div>
      ) : projects.length === 0 ? (
        <div className="rounded-lg border p-6 text-center text-sm text-muted-foreground">
          No projects found in namespace {namespace}.
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 lg:grid-cols-3">
          {projects.map((p) => (
            <div key={p.name} className="rounded-lg border bg-card p-4 space-y-2">
              <div className="flex items-start justify-between">
                <Link
                  to={`/projects/${namespace}/${p.name}`}
                  className="font-medium hover:underline"
                >
                  {p.displayName || p.name}
                </Link>
                <button
                  type="button"
                  onClick={() => void handleDelete(p.name)}
                  aria-label={`Delete ${p.name}`}
                  className="text-muted-foreground hover:text-destructive text-xs"
                >
                  Delete
                </button>
              </div>
              {p.description && <p className="text-sm text-muted-foreground">{p.description}</p>}
              <div className="text-xs text-muted-foreground">
                {p.repos?.length ?? 0} repo(s) · {p.agents?.length ?? 0} agent(s)
              </div>
            </div>
          ))}
        </div>
      )}
    </div>
  )
}
