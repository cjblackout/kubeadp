import React, { useEffect, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { api, Project } from '../api/client'

export const ProjectDetailPage: React.FC = () => {
  const { namespace = 'default', name = '' } = useParams()
  const navigate = useNavigate()
  const [project, setProject] = useState<Project | null>(null)
  const [displayName, setDisplayName] = useState('')
  const [description, setDescription] = useState('')
  const [error, setError] = useState<string | null>(null)

  useEffect(() => {
    const load = async () => {
      try {
        const res = await api.getProject(namespace, name)
        setProject(res)
        setDisplayName(res.displayName ?? '')
        setDescription(res.description ?? '')
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Failed to load project')
      }
    }
    void load()
  }, [namespace, name])

  const handleSave = async (e: React.FormEvent) => {
    e.preventDefault()
    try {
      const updated = await api.updateProject(namespace, name, {
        displayName,
        description,
      })
      setProject(updated)
      setError(null)
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update project')
    }
  }

  const handleDelete = async () => {
    try {
      await api.deleteProject(namespace, name)
      navigate('/projects')
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete project')
    }
  }

  return (
    <div className="space-y-6">
      <div className="flex items-center justify-between">
        <button
          type="button"
          onClick={() => navigate('/projects')}
          className="inline-flex items-center gap-2 text-sm text-muted-foreground hover:text-foreground"
        >
          Back to Projects
        </button>
        <button
          type="button"
          onClick={() => void handleDelete()}
          className="inline-flex items-center gap-2 rounded-md border border-destructive/50 px-3 py-1.5 text-sm text-destructive"
        >
          Delete Project
        </button>
      </div>

      {error && (
        <div className="rounded-md border border-destructive/50 bg-destructive/10 p-3 text-sm text-destructive">
          {error}
        </div>
      )}

      {project && (
        <form onSubmit={handleSave} className="space-y-4 rounded-lg border bg-card p-4">
          <h1 className="text-xl font-semibold">{project.displayName || project.name}</h1>
          <div>
            <label className="block text-sm font-medium">Display Name</label>
            <input
              type="text"
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              className="mt-1 w-full rounded-md border bg-background px-3 py-2 text-sm"
            />
          </div>
          <div>
            <label className="block text-sm font-medium">Description</label>
            <textarea
              value={description}
              onChange={(e) => setDescription(e.target.value)}
              rows={3}
              className="mt-1 w-full rounded-md border bg-background px-3 py-2 text-sm"
            />
          </div>
          <div className="flex justify-end">
            <button
              type="submit"
              className="inline-flex items-center gap-2 rounded-md bg-primary px-3 py-1.5 text-sm font-medium text-primary-foreground"
            >
              Save
            </button>
          </div>
        </form>
      )}
    </div>
  )
}
