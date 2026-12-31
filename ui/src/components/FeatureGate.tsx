import React, { createContext, useContext } from 'react'

export interface FeatureState {
  enabled: boolean
  reason?: string
  configFlow?: string
}

export type FeatureMap = Record<string, FeatureState>

const FeatureContext = createContext<FeatureMap>({})

export const FeatureProvider: React.FC<{ features: FeatureMap; children: React.ReactNode }> = ({
  features,
  children,
}) => <FeatureContext.Provider value={features}>{children}</FeatureContext.Provider>

export function useFeatures(): FeatureMap {
  return useContext(FeatureContext)
}

export function useFeature(key: string): FeatureState {
  const features = useFeatures()
  return features[key] ?? { enabled: false }
}

export const FeatureGate: React.FC<{
  feature: string
  fallback?: React.ReactNode
  children: React.ReactNode
}> = ({ feature, fallback = null, children }) => {
  const state = useFeature(feature)
  if (!state.enabled) {
    return <>{fallback}</>
  }
  return <>{children}</>
}
