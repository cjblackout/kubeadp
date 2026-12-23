import React, { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import api, {
  ConfigResponse,
  WorkerConfigInput,
  WorkerHindsightConfigInput,
  WorkerRemoteControlInput,
  WorkerA2AInput,
  WorkerStallPolicyInput,
  ValueOrSecretRefInput,
} from '../api/client';
import { useToast } from '../contexts/ToastContext';
import FormShell, { FormSectionConfig } from './FormShell';
import Select from './Select';
import ListEditor from './ListEditor';
import TriSelect from './TriSelect';
import { PodSpecEditor } from './pod';
import type { AgentPodSpec } from './pod';
import type { InvalidYaml } from './pod/invalidYaml';
import { specPatch, text, number, list, filled } from '../forms/spec';

export interface ConfigFormProps {
  initial: ConfigResponse;
  onSuccess?: () => void;
  onCancel: () => void;
}

const labelClass =
  'block text-[11px] font-display font-medium text-stone-500 uppercase tracking-wider mb-1.5';
const inputClass =
  'block w-full px-3 py-2 rounded-lg border border-stone-200 bg-white shadow-sm focus:border-primary-500 focus:ring-primary-500 text-sm text-stone-700 placeholder:text-stone-400';
const monoInputClass = `${inputClass} font-mono placeholder:font-body`;
const helpClass = 'mt-1 text-xs text-stone-400';
type Tri = '' | 'true' | 'false';

function triToBool(v: Tri): boolean | undefined {
  return v === '' ? undefined : v === 'true';
}
function boolToTri(v: boolean | undefined): Tri {
  return v === undefined ? '' : v ? 'true' : 'false';
}
function setOrDel(o: Record<string, unknown>, k: string, v: unknown) {
  if (v === undefined || v === null || v === '') delete o[k];
  else o[k] = v;
}
function setObj(o: Record<string, unknown>, k: string, v: unknown) {
  if (v === undefined || v === null) delete o[k];
  else o[k] = v;
}

interface FieldProps {
  label: string;
  help?: string;
  htmlFor?: string;
  children: React.ReactNode;
  className?: string;
}
function Field({ label, help, htmlFor, children, className = '' }: FieldProps) {
  return (
    <div className={className}>
      <label htmlFor={htmlFor} className={labelClass}>
        {label}
      </label>
      {children}
      {help && <p className={helpClass}>{help}</p>}
    </div>
  );
}

interface OtelHeaderRow {
  name: string;
  value: string;
  srcName: string;
  srcKey: string;
  srcOptional: boolean;
}
interface AttrRow {
  key: string;
  value: string;
}
interface ProxyVal {
  value: string;
  srcName: string;
  srcKey: string;
  srcOptional: boolean;
}
const emptyProxyVal: ProxyVal = { value: '', srcName: '', srcKey: '', srcOptional: false };

export default function ConfigForm({ initial, onSuccess, onCancel }: ConfigFormProps) {
  const queryClient = useQueryClient();
  const { addToast } = useToast();

  const stored = (initial?.rawSpec ?? {}) as Record<string, any>;
  const w = stored.workerDefaults ?? {};

  // System
  const [clusterDomain, setClusterDomain] = useState(text(String(stored.clusterDomain ?? '')) ?? '');
  const [sysImage, setSysImage] = useState(stored.systemImage?.image ?? '');
  const [sysPolicy, setSysPolicy] = useState(stored.systemImage?.imagePullPolicy ?? '');

  // Cleanup
  const [ttl, setTtl] = useState(stored.cleanup?.ttlSecondsAfterFinished != null ? String(stored.cleanup.ttlSecondsAfterFinished) : '');
  const [maxRetained, setMaxRetained] = useState(stored.cleanup?.maxRetainedJobs != null ? String(stored.cleanup.maxRetainedJobs) : '');

  // Proxy
  const [httpProxy, setHttpProxy] = useState(stored.proxy?.httpProxy ?? '');
  const [httpsProxy, setHttpsProxy] = useState(stored.proxy?.httpsProxy ?? '');
  const [noProxy, setNoProxy] = useState(stored.proxy?.noProxy ?? '');

  // Observability
  const otel = stored.observability?.openTelemetry ?? {};
  const [otelEnabled, setOtelEnabled] = useState<Tri>(boolToTri(otel.enabled));
  const [otelEndpoint, setOtelEndpoint] = useState(otel.endpoint ?? '');
  const [otelHeaders, setOtelHeaders] = useState<OtelHeaderRow[]>(
    Object.entries((otel.headers ?? {}) as Record<string, { value?: string; valueFrom?: { secretKeyRef?: { name?: string; key?: string; optional?: boolean } } }>).map(
      ([name, v]) => ({
        name,
        value: v.value ?? '',
        srcName: v.valueFrom?.secretKeyRef?.name ?? '',
        srcKey: v.valueFrom?.secretKeyRef?.key ?? '',
        srcOptional: !!v.valueFrom?.secretKeyRef?.optional,
      }),
    ),
  );
  const [otelLlm, setOtelLlm] = useState<Tri>(boolToTri(otel.enableLLMTraces));
  const [otelRecord, setOtelRecord] = useState<Tri>(boolToTri(otel.recordContent));
  const [otelAttrs, setOtelAttrs] = useState<AttrRow[]>(
    Object.entries((otel.resourceAttributes ?? {}) as Record<string, string>).map(([key, value]) => ({ key, value })),
  );

  // Agent defaults
  const ad = stored.agentDefaults ?? {};
  const [agentWorkspace, setAgentWorkspace] = useState(ad.workspaceDir ?? '');
  const [agentPod, setAgentPod] = useState<AgentPodSpec | undefined>(ad.podSpec as AgentPodSpec | undefined);
  const [caName, setCaName] = useState(ad.caBundle?.configMapRef?.name ?? '');
  const [caKey, setCaKey] = useState(ad.caBundle?.configMapRef?.key ?? '');
  const [caSrcName, setCaSrcName] = useState(ad.caBundle?.secretRef?.name ?? '');
  const [caSrcKey, setCaSrcKey] = useState(ad.caBundle?.secretRef?.key ?? '');
  const [caSrcOptional, setCaSrcOptional] = useState<boolean>(!!ad.caBundle?.secretRef?.optional);
  const [agentPullSecrets, setAgentPullSecrets] = useState<string[]>(
    ((ad.imagePullSecrets ?? []) as { name?: string }[]).map((s) => s.name ?? ''),
  );
  const [invalidYaml, setInvalidYaml] = useState<InvalidYaml>({});

  // Worker defaults - scalars
  const [wdMaxParallel, setWdMaxParallel] = useState(w.maxParallel != null ? String(w.maxParallel) : '');
  const [wdGc, setWdGc] = useState(w.gcMaxAgeDays != null ? String(w.gcMaxAgeDays) : '');
  const [wdStallMinutes, setWdStallMinutes] = useState(w.stallMinutes != null ? String(w.stallMinutes) : '');
  const [wdLaunch, setWdLaunch] = useState(w.launchTimeoutSecs != null ? String(w.launchTimeoutSecs) : '');
  const [wdShutdown, setWdShutdown] = useState(w.shutdownGraceSecs != null ? String(w.shutdownGraceSecs) : '');
  const [wdDefaultModel, setWdDefaultModel] = useState(w.defaultModel ?? '');
  const [wdDefaultEffort, setWdDefaultEffort] = useState(w.defaultEffort ?? '');
  const [wdDefaultBaseBranch, setWdDefaultBaseBranch] = useState(w.defaultBaseBranch ?? '');
  const [wdDefaultEngine, setWdDefaultEngine] = useState<string>(w.defaultEngine ?? '');
  const [wdMaxRuntime, setWdMaxRuntime] = useState(w.maxRuntime ?? '');
  const [wdJobsDir, setWdJobsDir] = useState(w.jobsDirName ?? '');
  const [wdReposRoot, setWdReposRoot] = useState(w.reposRoot ?? '');

  // Worker defaults - stall policy
  const sp = (w.stallPolicy ?? {}) as WorkerStallPolicyInput;
  const [wdStallEnabled, setWdStallEnabled] = useState<Tri>(boolToTri(sp.enabled));
  const [wdStallThreshold, setWdStallThreshold] = useState(sp.threshold ?? '');
  const [wdStallMaxRetries, setWdStallMaxRetries] = useState(sp.maxRetries != null ? String(sp.maxRetries) : '');
  const [wdStallBackoff, setWdStallBackoff] = useState(sp.backoff ?? '');
  const [wdStallBackoffMax, setWdStallBackoffMax] = useState(sp.backoffMax ?? '');

  // Worker defaults - proxy (value or secret)
  const wp = (w.proxy ?? {}) as { http?: ValueOrSecretRefInput; https?: ValueOrSecretRefInput; noProxy?: ValueOrSecretRefInput };
  const seedProxyVal = (v?: ValueOrSecretRefInput): ProxyVal => ({
    value: v?.value ?? '',
    srcName: v?.secretKeyRef?.name ?? '',
    srcKey: v?.secretKeyRef?.key ?? '',
    srcOptional: !!v?.secretKeyRef?.optional,
  });
  const [wdProxyHttp, setWdProxyHttp] = useState<ProxyVal>(seedProxyVal(wp.http));
  const [wdProxyHttps, setWdProxyHttps] = useState<ProxyVal>(seedProxyVal(wp.https));
  const [wdProxyNoProxy, setWdProxyNoProxy] = useState<ProxyVal>(seedProxyVal(wp.noProxy));

  // Worker defaults - hindsight
  const wh = (w.hindsight ?? {}) as WorkerHindsightConfigInput;
  const [wdHindEnabled, setWdHindEnabled] = useState<Tri>(boolToTri(wh.enabled));
  const [wdHindBank, setWdHindBank] = useState(wh.bank ?? '');
  const [wdHindTag, setWdHindTag] = useState(wh.tag ?? '');
  const [wdHindUrl, setWdHindUrl] = useState(wh.url ?? '');
  const [wdHindProfile, setWdHindProfile] = useState(wh.profile ?? '');
  const [wdHindAutoRecall, setWdHindAutoRecall] = useState<Tri>(boolToTri(wh.autoRecall));
  const [wdHindAutoRetain, setWdHindAutoRetain] = useState<Tri>(boolToTri(wh.autoRetain));
  const [wdHindTurnSync, setWdHindTurnSync] = useState<Tri>(boolToTri(wh.turnSync));
  const [wdHindApiName, setWdHindApiName] = useState(wh.apiKeySecretRef?.name ?? '');
  const [wdHindApiKey, setWdHindApiKey] = useState(wh.apiKeySecretRef?.key ?? '');
  const [wdHindApiOptional, setWdHindApiOptional] = useState<boolean>(!!wh.apiKeySecretRef?.optional);

  // Worker defaults - remote control
  const wr = (w.remoteControl ?? {}) as WorkerRemoteControlInput;
  const [wdRcEnabled, setWdRcEnabled] = useState<Tri>(boolToTri(wr.enabled));
  const [wdRcAutostart, setWdRcAutostart] = useState<Tri>(boolToTri(wr.autostart));
  const [wdRcCheckSecs, setWdRcCheckSecs] = useState(wr.checkSecs != null ? String(wr.checkSecs) : '');

  // Worker defaults - A2A
  const wa = (w.a2a ?? {}) as WorkerA2AInput;
  const [wdA2aEnabled, setWdA2aEnabled] = useState<Tri>(boolToTri(wa.enabled));
  const [wdA2aInterrupt, setWdA2aInterrupt] = useState(wa.interruptMinSecs != null ? String(wa.interruptMinSecs) : '');
  const [wdA2aLiveStdin, setWdA2aLiveStdin] = useState<Tri>(boolToTri(wa.liveStdin));
  const [wdA2aLiveIdle, setWdA2aLiveIdle] = useState(wa.liveIdleSecs != null ? String(wa.liveIdleSecs) : '');
  const [wdA2aMcp, setWdA2aMcp] = useState<Tri>(boolToTri(wa.mcpEnabled));
  const [wdA2aAck, setWdA2aAck] = useState(wa.ackSecs != null ? String(wa.ackSecs) : '');
  const [wdA2aForce, setWdA2aForce] = useState(wa.forceSecs != null ? String(wa.forceSecs) : '');
  const [wdA2aEcho, setWdA2aEcho] = useState<Tri>(boolToTri(wa.echo));
  const [wdA2aInboxTtl, setWdA2aInboxTtl] = useState(wa.inboxTtlSecs != null ? String(wa.inboxTtlSecs) : '');

  // Worker defaults - sandbox
  const ws = (w.sandbox ?? {}) as { roPaths?: string[]; envAllow?: string[] };
  const [wdSandboxRoPaths, setWdSandboxRoPaths] = useState<string[]>(ws.roPaths ?? []);
  const [wdSandboxEnvAllow, setWdSandboxEnvAllow] = useState<string[]>(ws.envAllow ?? []);

  // Job defaults
  const jd = stored.jobDefaults ?? {};
  const [jdModel, setJdModel] = useState(jd.model ?? '');
  const [jdEffort, setJdEffort] = useState(jd.effort ?? '');
  const [jdSandbox, setJdSandbox] = useState<Tri>(boolToTri(jd.sandbox));
  const [jdProxy, setJdProxy] = useState(jd.proxy ?? '');
  const jh = (jd.hindsight ?? {}) as { enabled?: boolean; bank?: string; query?: string; turnSync?: boolean };
  const [jdHindEnabled, setJdHindEnabled] = useState<Tri>(boolToTri(jh.enabled));
  const [jdHindBank, setJdHindBank] = useState(jh.bank ?? '');
  const [jdHindQuery, setJdHindQuery] = useState(jh.query ?? '');
  const [jdHindTurnSync, setJdHindTurnSync] = useState<Tri>(boolToTri(jh.turnSync));

  // A2A audit
  const [a2aAudit, setA2aAudit] = useState<Tri>(boolToTri(stored.a2a?.audit?.enabled));

  const buildSpec = (): Record<string, unknown> => {
    const spec: Record<string, any> = { ...stored };

    setOrDel(spec, 'clusterDomain', text(clusterDomain));

    setObj(spec, 'systemImage', filled({ image: text(sysImage), imagePullPolicy: text(sysPolicy) }));

    setObj(spec, 'cleanup', filled({ ttlSecondsAfterFinished: number(ttl), maxRetainedJobs: number(maxRetained) }));

    setObj(spec, 'proxy', filled({ httpProxy: text(httpProxy), httpsProxy: text(httpsProxy), noProxy: text(noProxy) }));

    const otelHeadersObj: Record<string, unknown> = {};
    for (const r of otelHeaders) {
      const name = r.name.trim();
      if (!name) continue;
      const v: Record<string, unknown> = {};
      if (r.value.trim()) v.value = r.value.trim();
      if (r.srcName.trim()) v.valueFrom = { secretKeyRef: filled({ name: r.srcName.trim(), key: text(r.srcKey), optional: r.srcOptional ? true : undefined }) };
      if (v.value || v.valueFrom) otelHeadersObj[name] = v;
    }
    const otelAttrsObj: Record<string, string> = {};
    for (const r of otelAttrs) {
      const k = r.key.trim();
      if (k) otelAttrsObj[k] = r.value;
    }
    const otelObj = filled({
      enabled: triToBool(otelEnabled),
      endpoint: text(otelEndpoint),
      headers: Object.keys(otelHeadersObj).length ? otelHeadersObj : undefined,
      enableLLMTraces: triToBool(otelLlm),
      recordContent: triToBool(otelRecord),
      resourceAttributes: Object.keys(otelAttrsObj).length ? otelAttrsObj : undefined,
    });
    setObj(spec, 'observability', otelObj ? filled({ openTelemetry: otelObj }) : undefined);

    const caBundleObj = filled({
      configMapRef: caName.trim() ? filled({ name: caName.trim(), key: text(caKey) }) : undefined,
      secretRef: caSrcName.trim() ? filled({ name: caSrcName.trim(), key: text(caSrcKey), optional: caSrcOptional ? true : undefined }) : undefined,
    });
    const agentPullSecretsFiltered = agentPullSecrets.filter((s) => s.trim()).map((s) => ({ name: s.trim() }));
    const agentDefaultsObj = filled({
      workspaceDir: text(agentWorkspace),
      podSpec: agentPod,
      caBundle: caBundleObj,
      imagePullSecrets: agentPullSecretsFiltered.length ? agentPullSecretsFiltered : undefined,
    });
    setObj(spec, 'agentDefaults', agentDefaultsObj);

    const proxyValObj = (p: ProxyVal) =>
      filled({
        value: text(p.value),
        secretKeyRef: p.srcName.trim() ? filled({ name: p.srcName.trim(), key: text(p.srcKey), optional: p.srcOptional ? true : undefined }) : undefined,
      });
    const wd: Record<string, any> = { ...w };
    setOrDel(wd, 'maxParallel', number(wdMaxParallel));
    setOrDel(wd, 'gcMaxAgeDays', number(wdGc));
    setOrDel(wd, 'stallMinutes', number(wdStallMinutes));
    setOrDel(wd, 'launchTimeoutSecs', number(wdLaunch));
    setOrDel(wd, 'shutdownGraceSecs', number(wdShutdown));
    setOrDel(wd, 'defaultModel', text(wdDefaultModel));
    setOrDel(wd, 'defaultEffort', text(wdDefaultEffort));
    setOrDel(wd, 'defaultBaseBranch', text(wdDefaultBaseBranch));
    setOrDel(wd, 'defaultEngine', text(wdDefaultEngine));
    setOrDel(wd, 'maxRuntime', text(wdMaxRuntime));
    setOrDel(wd, 'jobsDirName', text(wdJobsDir));
    setOrDel(wd, 'reposRoot', text(wdReposRoot));
    setObj(wd, 'stallPolicy', filled({ ...sp, enabled: triToBool(wdStallEnabled), threshold: text(wdStallThreshold), maxRetries: number(wdStallMaxRetries), backoff: text(wdStallBackoff), backoffMax: text(wdStallBackoffMax) }));
    setObj(wd, 'proxy', filled({ http: proxyValObj(wdProxyHttp), https: proxyValObj(wdProxyHttps), noProxy: proxyValObj(wdProxyNoProxy) }));
    setObj(wd, 'hindsight', filled({ ...wh, enabled: triToBool(wdHindEnabled), bank: text(wdHindBank), tag: text(wdHindTag), url: text(wdHindUrl), profile: text(wdHindProfile), autoRecall: triToBool(wdHindAutoRecall), autoRetain: triToBool(wdHindAutoRetain), turnSync: triToBool(wdHindTurnSync), apiKeySecretRef: wdHindApiName.trim() ? filled({ name: wdHindApiName.trim(), key: text(wdHindApiKey), optional: wdHindApiOptional ? true : undefined }) : undefined }));
    setObj(wd, 'remoteControl', filled({ ...wr, enabled: triToBool(wdRcEnabled), autostart: triToBool(wdRcAutostart), checkSecs: number(wdRcCheckSecs) }));
    setObj(wd, 'a2a', filled({ ...wa, enabled: triToBool(wdA2aEnabled), interruptMinSecs: number(wdA2aInterrupt), liveStdin: triToBool(wdA2aLiveStdin), liveIdleSecs: number(wdA2aLiveIdle), mcpEnabled: triToBool(wdA2aMcp), ackSecs: number(wdA2aAck), forceSecs: number(wdA2aForce), echo: triToBool(wdA2aEcho), inboxTtlSecs: number(wdA2aInboxTtl) }));
    setObj(wd, 'sandbox', filled({ roPaths: list(wdSandboxRoPaths), envAllow: list(wdSandboxEnvAllow) }));
    setObj(spec, 'workerDefaults', filled(wd));

    const jdObj = filled({
      model: text(jdModel),
      effort: text(jdEffort),
      sandbox: triToBool(jdSandbox),
      hindsight: filled({ ...jh, enabled: triToBool(jdHindEnabled), bank: text(jdHindBank), query: text(jdHindQuery), turnSync: triToBool(jdHindTurnSync) }),
      proxy: text(jdProxy),
    });
    setObj(spec, 'jobDefaults', jdObj);

    setObj(spec, 'a2a', a2aAudit === '' ? undefined : filled({ audit: { enabled: a2aAudit === 'true' } }));

    return spec;
  };

  const [original] = useState(() => buildSpec());

  const mutation = useMutation({
    mutationFn: () =>
      api.patchConfig({
        generation: initial?.generation,
        spec: specPatch(original, buildSpec()),
      }),
    onSuccess: () => {
      queryClient.invalidateQueries({ queryKey: ['config'] });
      addToast('Cluster configuration updated successfully', 'success');
      onSuccess?.();
    },
    onError: (err: Error) => {
      addToast(`Failed to update configuration: ${err.message}`, 'error');
    },
  });

  const changes = Object.keys(specPatch(original, buildSpec()));
  const hasInvalidYaml = Object.keys(invalidYaml).length > 0;

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    mutation.mutate();
  };

  const setProxyVal = (setter: React.Dispatch<React.SetStateAction<ProxyVal>>, patch: Partial<ProxyVal>) =>
    setter((p) => ({ ...p, ...patch }));

  const proxyValFields = (value: ProxyVal, setter: React.Dispatch<React.SetStateAction<ProxyVal>>, prefix: string) => (
    <div className="space-y-2">
      <input
        type="text"
        aria-label={`${prefix} value`}
        placeholder="http://proxy:3128"
        value={value.value}
        onChange={(e) => setProxyVal(setter, { value: e.target.value })}
        className={monoInputClass}
      />
      <div className="grid grid-cols-2 gap-2">
        <input
          type="text"
          aria-label={`${prefix} secret name`}
          placeholder="secret name"
          value={value.srcName}
          onChange={(e) => setProxyVal(setter, { srcName: e.target.value })}
          className={monoInputClass}
        />
        <input
          type="text"
          aria-label={`${prefix} secret key`}
          placeholder="secret key"
          value={value.srcKey}
          onChange={(e) => setProxyVal(setter, { srcKey: e.target.value })}
          className={monoInputClass}
        />
      </div>
    </div>
  );

  const sections: FormSectionConfig[] = [
    {
      id: 'section-system',
      title: 'System',
      description: 'Cluster domain, internal system image and automatic job cleanup.',
      render: () => (
        <div className="space-y-4">
          <Field label="Cluster Domain" help="Suffix for in-cluster service URLs (default cluster.local)." htmlFor="cfg-cluster-domain">
            <input id="cfg-cluster-domain" type="text" value={clusterDomain} onChange={(e) => setClusterDomain(e.target.value)} placeholder="cluster.local" className={monoInputClass} />
          </Field>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <Field label="System Image" help="Image for the context-init and plugin-init containers." htmlFor="cfg-sys-image">
              <input id="cfg-sys-image" type="text" value={sysImage} onChange={(e) => setSysImage(e.target.value)} placeholder="Default operator image" className={monoInputClass} />
            </Field>
            <Field label="System Image Pull Policy" htmlFor="cfg-sys-policy">
              <Select id="cfg-sys-policy" value={sysPolicy} onChange={setSysPolicy} options={[{ value: '', label: 'Default' }, { value: 'Always', label: 'Always' }, { value: 'IfNotPresent', label: 'IfNotPresent' }, { value: 'Never', label: 'Never' }]} />
            </Field>
          </div>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <Field label="TTL Seconds After Finished" help="Delete finished Jobs after this many seconds." htmlFor="cfg-ttl">
              <input id="cfg-ttl" type="number" min={0} value={ttl} onChange={(e) => setTtl(e.target.value)} placeholder="e.g. 3600" className={inputClass} />
            </Field>
            <Field label="Max Retained Jobs" help="Keep at most this many finished Jobs per namespace." htmlFor="cfg-max-retained">
              <input id="cfg-max-retained" type="number" min={0} value={maxRetained} onChange={(e) => setMaxRetained(e.target.value)} placeholder="e.g. 100" className={inputClass} />
            </Field>
          </div>
        </div>
      ),
    },
    {
      id: 'section-proxy',
      title: 'Proxy',
      description: 'Cluster-wide HTTP/HTTPS proxy injected into every generated Pod.',
      render: () => (
        <div className="space-y-4">
          <Field label="HTTP Proxy" help="URL for HTTP traffic." htmlFor="cfg-http-proxy">
            <input id="cfg-http-proxy" type="text" value={httpProxy} onChange={(e) => setHttpProxy(e.target.value)} placeholder="http://proxy:3128" className={monoInputClass} />
          </Field>
          <Field label="HTTPS Proxy" help="URL for HTTPS traffic." htmlFor="cfg-https-proxy">
            <input id="cfg-https-proxy" type="text" value={httpsProxy} onChange={(e) => setHttpsProxy(e.target.value)} placeholder="http://proxy:3128" className={monoInputClass} />
          </Field>
          <Field label="No Proxy" help="Comma-separated hosts that bypass the proxy." htmlFor="cfg-no-proxy">
            <input id="cfg-no-proxy" type="text" value={noProxy} onChange={(e) => setNoProxy(e.target.value)} placeholder="localhost,10.0.0.0/8" className={monoInputClass} />
          </Field>
        </div>
      ),
    },
    {
      id: 'section-observability',
      title: 'Observability',
      description: 'OpenTelemetry telemetry for OpenCode agent Pods.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
            <TriSelect id="cfg-otel-enabled" value={otelEnabled} onChange={setOtelEnabled} label="Telemetry" hint="Injects the OTLP endpoint into agent Pods." effectiveDefault="Off" />
            <TriSelect id="cfg-otel-llm" value={otelLlm} onChange={setOtelLlm} label="LLM Traces" hint="Record LLM call spans with GenAI conventions." effectiveDefault="Off" />
            <TriSelect id="cfg-otel-record" value={otelRecord} onChange={setOtelRecord} label="Record Content" hint="Capture full prompt/response content (sensitive)." effectiveDefault="Off" />
          </div>
          <Field label="OTLP Endpoint" help="OTLP/HTTP collector endpoint, required when enabled." htmlFor="cfg-otel-endpoint">
            <input id="cfg-otel-endpoint" type="text" value={otelEndpoint} onChange={(e) => setOtelEndpoint(e.target.value)} placeholder="http://otel-collector.observability:4318" className={monoInputClass} />
          </Field>
          <div>
            <span className={labelClass}>Collector Headers</span>
            <p className={helpClass}>Optional authentication headers; values may come from a Secret.</p>
            <div className="mt-2 space-y-2">
              {otelHeaders.map((r, i) => (
                <div key={i} className="grid grid-cols-1 sm:grid-cols-2 gap-2 items-center">
                  <input type="text" aria-label={`Header ${i + 1} name`} placeholder="header name" value={r.name} onChange={(e) => setOtelHeaders(otelHeaders.map((x, xi) => (xi === i ? { ...x, name: e.target.value } : x)))} className={monoInputClass} />
                  <input type="text" aria-label={`Header ${i + 1} value`} placeholder="value" value={r.value} onChange={(e) => setOtelHeaders(otelHeaders.map((x, xi) => (xi === i ? { ...x, value: e.target.value } : x)))} className={monoInputClass} />
                  <input type="text" aria-label={`Header ${i + 1} secret name`} placeholder="secret name" value={r.srcName} onChange={(e) => setOtelHeaders(otelHeaders.map((x, xi) => (xi === i ? { ...x, srcName: e.target.value } : x)))} className={monoInputClass} />
                  <div className="flex items-center gap-2">
                    <input type="text" aria-label={`Header ${i + 1} secret key`} placeholder="secret key" value={r.srcKey} onChange={(e) => setOtelHeaders(otelHeaders.map((x, xi) => (xi === i ? { ...x, srcKey: e.target.value } : x)))} className={monoInputClass} />
                    <button type="button" aria-label={`Remove header ${i + 1}`} className="text-xs text-red-500 hover:text-red-600" onClick={() => setOtelHeaders(otelHeaders.filter((_, xi) => xi !== i))}>
                      Remove
                    </button>
                  </div>
                </div>
              ))}
              <button type="button" className="text-xs text-primary-600 hover:text-primary-700" onClick={() => setOtelHeaders([...otelHeaders, { name: '', value: '', srcName: '', srcKey: '', srcOptional: false }])}>
                Add Header
              </button>
            </div>
          </div>
          <div>
            <span className={labelClass}>Resource Attributes</span>
            <p className={helpClass}>Extra key/value attributes added to every span.</p>
            <div className="mt-2 space-y-2">
              {otelAttrs.map((r, i) => (
                <div key={i} className="grid grid-cols-1 sm:grid-cols-[1fr_1fr_auto] gap-2 items-center">
                  <input type="text" aria-label={`Attribute ${i + 1} key`} placeholder="key" value={r.key} onChange={(e) => setOtelAttrs(otelAttrs.map((x, xi) => (xi === i ? { ...x, key: e.target.value } : x)))} className={monoInputClass} />
                  <input type="text" aria-label={`Attribute ${i + 1} value`} placeholder="value" value={r.value} onChange={(e) => setOtelAttrs(otelAttrs.map((x, xi) => (xi === i ? { ...x, value: e.target.value } : x)))} className={monoInputClass} />
                  <button type="button" aria-label={`Remove attribute ${i + 1}`} className="text-xs text-red-500 hover:text-red-600" onClick={() => setOtelAttrs(otelAttrs.filter((_, xi) => xi !== i))}>
                    Remove
                  </button>
                </div>
              ))}
              <button type="button" className="text-xs text-primary-600 hover:text-primary-700" onClick={() => setOtelAttrs([...otelAttrs, { key: '', value: '' }])}>
                Add Attribute
              </button>
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-agent-defaults',
      title: 'Agent Defaults',
      description: 'Baseline settings applied to every Agent that does not set them itself.',
      render: () => (
        <div className="space-y-4">
          <Field label="Workspace Directory" help="Default working directory for Agents (must start with /)." htmlFor="cfg-ad-workspace">
            <input id="cfg-ad-workspace" type="text" value={agentWorkspace} onChange={(e) => setAgentWorkspace(e.target.value)} placeholder="/workspace" className={monoInputClass} />
          </Field>
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <Field label="CA Bundle (ConfigMap)" help="ConfigMap providing custom CA certificates." htmlFor="cfg-ad-ca-cm">
              <div className="grid grid-cols-2 gap-2">
                <input id="cfg-ad-ca-cm" type="text" aria-label="CA ConfigMap name" placeholder="name" value={caName} onChange={(e) => setCaName(e.target.value)} className={monoInputClass} />
                <input type="text" aria-label="CA ConfigMap key" placeholder="key" value={caKey} onChange={(e) => setCaKey(e.target.value)} className={monoInputClass} />
              </div>
            </Field>
            <Field label="CA Bundle (Secret)" help="Secret providing custom CA certificates." htmlFor="cfg-ad-ca-secret">
              <div className="grid grid-cols-2 gap-2">
                <input id="cfg-ad-ca-secret" type="text" aria-label="CA Secret name" placeholder="name" value={caSrcName} onChange={(e) => setCaSrcName(e.target.value)} className={monoInputClass} />
                <input type="text" aria-label="CA Secret key" placeholder="key" value={caSrcKey} onChange={(e) => setCaSrcKey(e.target.value)} className={monoInputClass} />
              </div>
            </Field>
          </div>
          <Field label="Image Pull Secrets" help="Secrets added to every Agent for pulling images.">
            <ListEditor variant="simple" values={agentPullSecrets} onChange={setAgentPullSecrets} placeholder="secret-name" addLabel="Add Secret" emptyText="None added." />
          </Field>
          <div>
            <span className={labelClass}>Pod Configuration</span>
            <p className={helpClass}>Scheduling, resources, security and extra volumes for every Agent.</p>
            <div className="mt-2">
              <PodSpecEditor value={agentPod} onChange={setAgentPod} schemaKind="Agent" onInvalidYamlChange={setInvalidYaml} />
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-worker-defaults',
      title: 'Worker Defaults',
      description: 'Cluster-wide defaults merged under each Agent worker setting.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
            <Field label="Default Engine" help="Engine used when an Agent does not set one." htmlFor="cfg-wd-engine">
              <Select id="cfg-wd-engine" value={wdDefaultEngine} onChange={setWdDefaultEngine} options={[{ value: '', label: 'Default' }, { value: 'opencode', label: 'opencode' }, { value: 'antigravity', label: 'antigravity' }, { value: 'claude-code', label: 'claude-code' }]} />
            </Field>
            <Field label="Default Model" help="Model passed to jobs by default." htmlFor="cfg-wd-model">
              <input id="cfg-wd-model" type="text" value={wdDefaultModel} onChange={(e) => setWdDefaultModel(e.target.value)} placeholder="model-name" className={monoInputClass} />
            </Field>
            <Field label="Default Effort" help="Reasoning effort used by default." htmlFor="cfg-wd-effort">
              <Select id="cfg-wd-effort" value={wdDefaultEffort} onChange={setWdDefaultEffort} options={[{ value: '', label: 'Default' }, { value: 'low', label: 'low' }, { value: 'medium', label: 'medium' }, { value: 'high', label: 'high' }, { value: 'max', label: 'max' }]} />
            </Field>
            <Field label="Max Parallel" help="Concurrent jobs per worker (1-64)." htmlFor="cfg-wd-parallel">
              <input id="cfg-wd-parallel" type="number" min={1} max={64} value={wdMaxParallel} onChange={(e) => setWdMaxParallel(e.target.value)} placeholder="e.g. 4" className={inputClass} />
            </Field>
            <Field label="GC Max Age Days" help="Age before completed jobs are garbage collected." htmlFor="cfg-wd-gc">
              <input id="cfg-wd-gc" type="number" min={1} value={wdGc} onChange={(e) => setWdGc(e.target.value)} placeholder="e.g. 7" className={inputClass} />
            </Field>
            <Field label="Stall Minutes" help="Inactivity before a job is flagged stalled." htmlFor="cfg-wd-stall-min">
              <input id="cfg-wd-stall-min" type="number" min={1} value={wdStallMinutes} onChange={(e) => setWdStallMinutes(e.target.value)} placeholder="e.g. 20" className={inputClass} />
            </Field>
            <Field label="Max Runtime" help="Maximum execution duration for jobs." htmlFor="cfg-wd-max-runtime">
              <input id="cfg-wd-max-runtime" type="text" value={wdMaxRuntime} onChange={(e) => setWdMaxRuntime(e.target.value)} placeholder="e.g. 2h" className={monoInputClass} />
            </Field>
            <Field label="Launch Timeout (s)" help="Timeout for launching the agent process." htmlFor="cfg-wd-launch">
              <input id="cfg-wd-launch" type="number" min={1} value={wdLaunch} onChange={(e) => setWdLaunch(e.target.value)} placeholder="e.g. 60" className={inputClass} />
            </Field>
            <Field label="Shutdown Grace (s)" help="Graceful shutdown period for job processes." htmlFor="cfg-wd-shutdown">
              <input id="cfg-wd-shutdown" type="number" min={1} value={wdShutdown} onChange={(e) => setWdShutdown(e.target.value)} placeholder="e.g. 30" className={inputClass} />
            </Field>
            <Field label="Default Base Branch" help="Base branch for git worktrees." htmlFor="cfg-wd-base">
              <input id="cfg-wd-base" type="text" value={wdDefaultBaseBranch} onChange={(e) => setWdDefaultBaseBranch(e.target.value)} placeholder="main" className={monoInputClass} />
            </Field>
            <Field label="Jobs Directory" help="Directory name for job worktrees." htmlFor="cfg-wd-jobs-dir">
              <input id="cfg-wd-jobs-dir" type="text" value={wdJobsDir} onChange={(e) => setWdJobsDir(e.target.value)} placeholder="jobs" className={monoInputClass} />
            </Field>
            <Field label="Repos Root" help="Path to the bare repository cache." htmlFor="cfg-wd-repos-root">
              <input id="cfg-wd-repos-root" type="text" value={wdReposRoot} onChange={(e) => setWdReposRoot(e.target.value)} placeholder="/var/lib/repos" className={monoInputClass} />
            </Field>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Stall Policy</h4>
            <div className="max-w-xs">
              <TriSelect id="cfg-wd-stall-enabled" value={wdStallEnabled} onChange={setWdStallEnabled} label="Enabled" hint="Retry stalled jobs before aborting." effectiveDefault="On" />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-4">
              <Field label="Threshold" help="No-progress window before retrying." htmlFor="cfg-wd-stall-threshold">
                <input id="cfg-wd-stall-threshold" type="text" value={wdStallThreshold} onChange={(e) => setWdStallThreshold(e.target.value)} placeholder="20m" className={monoInputClass} />
              </Field>
              <Field label="Max Retries" help="Retries before the job is aborted." htmlFor="cfg-wd-stall-retries">
                <input id="cfg-wd-stall-retries" type="number" min={0} max={10} value={wdStallMaxRetries} onChange={(e) => setWdStallMaxRetries(e.target.value)} placeholder="2" className={inputClass} />
              </Field>
              <Field label="Backoff" help="Retry backoff (minimum)." htmlFor="cfg-wd-stall-backoff">
                <input id="cfg-wd-stall-backoff" type="text" value={wdStallBackoff} onChange={(e) => setWdStallBackoff(e.target.value)} placeholder="1m" className={monoInputClass} />
              </Field>
              <Field label="Backoff Max" help="Retry backoff (maximum)." htmlFor="cfg-wd-stall-backoff-max">
                <input id="cfg-wd-stall-backoff-max" type="text" value={wdStallBackoffMax} onChange={(e) => setWdStallBackoffMax(e.target.value)} placeholder="10m" className={monoInputClass} />
              </Field>
            </div>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Sandbox</h4>
            <Field label="Read-Only Paths" help="Absolute paths the sandbox may read.">
              <ListEditor variant="simple" values={wdSandboxRoPaths} onChange={setWdSandboxRoPaths} placeholder="/var/lib" addLabel="Add Path" emptyText="None configured." />
            </Field>
            <Field label="Allowed Environment Variables" help="Environment variables the sandbox may read.">
              <ListEditor variant="simple" values={wdSandboxEnvAllow} onChange={setWdSandboxEnvAllow} placeholder="PATH" addLabel="Add Variable" emptyText="None configured." />
            </Field>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Proxy</h4>
            <div className="grid grid-cols-1 sm:grid-cols-3 gap-4">
              <Field label="HTTP" help="Value or Secret key for HTTP traffic.">{proxyValFields(wdProxyHttp, setWdProxyHttp, 'HTTP')}</Field>
              <Field label="HTTPS" help="Value or Secret key for HTTPS traffic.">{proxyValFields(wdProxyHttps, setWdProxyHttps, 'HTTPS')}</Field>
              <Field label="No Proxy" help="Value or Secret key for bypass hosts.">{proxyValFields(wdProxyNoProxy, setWdProxyNoProxy, 'No Proxy')}</Field>
            </div>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Hindsight Memory</h4>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <TriSelect id="cfg-wd-hind-enabled" value={wdHindEnabled} onChange={setWdHindEnabled} label="Enabled" hint="Turn on Hindsight memory." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-hind-recall" value={wdHindAutoRecall} onChange={setWdHindAutoRecall} label="Auto Recall" hint="Recall related memories automatically." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-hind-retain" value={wdHindAutoRetain} onChange={setWdHindAutoRetain} label="Auto Retain" hint="Retain new memories automatically." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-hind-turn" value={wdHindTurnSync} onChange={setWdHindTurnSync} label="Turn Sync" hint="Flush the bank after every turn." effectiveDefault="Off" />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <Field label="Bank" help="Memory bank identifier." htmlFor="cfg-wd-hind-bank">
                <input id="cfg-wd-hind-bank" type="text" value={wdHindBank} onChange={(e) => setWdHindBank(e.target.value)} placeholder="bank-name" className={monoInputClass} />
              </Field>
              <Field label="Tag" help="Tag applied to stored memories." htmlFor="cfg-wd-hind-tag">
                <input id="cfg-wd-hind-tag" type="text" value={wdHindTag} onChange={(e) => setWdHindTag(e.target.value)} placeholder="tag" className={monoInputClass} />
              </Field>
              <Field label="URL" help="Hindsight service URL." htmlFor="cfg-wd-hind-url">
                <input id="cfg-wd-hind-url" type="text" value={wdHindUrl} onChange={(e) => setWdHindUrl(e.target.value)} placeholder="https://hindsight.local" className={monoInputClass} />
              </Field>
              <Field label="Profile" help="Hindsight profile." htmlFor="cfg-wd-hind-profile">
                <input id="cfg-wd-hind-profile" type="text" value={wdHindProfile} onChange={(e) => setWdHindProfile(e.target.value)} placeholder="profile" className={monoInputClass} />
              </Field>
              <Field label="API Key Secret" help="Secret holding the Hindsight API key." htmlFor="cfg-wd-hind-api">
                <div className="grid grid-cols-2 gap-2">
                  <input id="cfg-wd-hind-api" type="text" aria-label="API key secret name" placeholder="name" value={wdHindApiName} onChange={(e) => setWdHindApiName(e.target.value)} className={monoInputClass} />
                  <input type="text" aria-label="API key secret key" placeholder="key" value={wdHindApiKey} onChange={(e) => setWdHindApiKey(e.target.value)} className={monoInputClass} />
                </div>
              </Field>
            </div>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Remote Control</h4>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <TriSelect id="cfg-wd-rc-enabled" value={wdRcEnabled} onChange={setWdRcEnabled} label="Enabled" hint="Start the remote control daemon." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-rc-autostart" value={wdRcAutostart} onChange={setWdRcAutostart} label="Autostart" hint="Start the daemon when the worker starts." effectiveDefault="Off" />
            </div>
            <div className="max-w-[200px]">
              <Field label="Check Seconds" help="Remote control check interval (min 10)." htmlFor="cfg-wd-rc-check">
                <input id="cfg-wd-rc-check" type="number" min={10} value={wdRcCheckSecs} onChange={(e) => setWdRcCheckSecs(e.target.value)} placeholder="30" className={inputClass} />
              </Field>
            </div>
          </div>

          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Agent-to-Agent (A2A)</h4>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <TriSelect id="cfg-wd-a2a-enabled" value={wdA2aEnabled} onChange={setWdA2aEnabled} label="Enabled" hint="Enable A2A messaging." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-a2a-mcp" value={wdA2aMcp} onChange={setWdA2aMcp} label="MCP Tools" hint="Expose A2A MCP tools." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-a2a-stdin" value={wdA2aLiveStdin} onChange={setWdA2aLiveStdin} label="Live Stdin" hint="Use the live stdin transport." effectiveDefault="Off" />
              <TriSelect id="cfg-wd-a2a-echo" value={wdA2aEcho} onChange={setWdA2aEcho} label="Echo" hint="Echo A2A messages into transcripts." effectiveDefault="Off" />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-3 gap-4">
              <Field label="Interrupt Min (s)" help="Minimum gap between interrupt steps." htmlFor="cfg-wd-a2a-interrupt">
                <input id="cfg-wd-a2a-interrupt" type="number" min={0} value={wdA2aInterrupt} onChange={(e) => setWdA2aInterrupt(e.target.value)} placeholder="0" className={inputClass} />
              </Field>
              <Field label="Live Idle (s)" help="Idle seconds before the live channel closes." htmlFor="cfg-wd-a2a-live">
                <input id="cfg-wd-a2a-live" type="number" min={0} value={wdA2aLiveIdle} onChange={(e) => setWdA2aLiveIdle(e.target.value)} placeholder="0" className={inputClass} />
              </Field>
              <Field label="Ack (s)" help="Escalation ack window." htmlFor="cfg-wd-a2a-ack">
                <input id="cfg-wd-a2a-ack" type="number" min={0} value={wdA2aAck} onChange={(e) => setWdA2aAck(e.target.value)} placeholder="0" className={inputClass} />
              </Field>
              <Field label="Force (s)" help="Escalation force timeout (0 = never)." htmlFor="cfg-wd-a2a-force">
                <input id="cfg-wd-a2a-force" type="number" min={0} value={wdA2aForce} onChange={(e) => setWdA2aForce(e.target.value)} placeholder="0" className={inputClass} />
              </Field>
              <Field label="Inbox TTL (s)" help="Inbox message TTL (min 10)." htmlFor="cfg-wd-a2a-inbox">
                <input id="cfg-wd-a2a-inbox" type="number" min={10} value={wdA2aInboxTtl} onChange={(e) => setWdA2aInboxTtl(e.target.value)} placeholder="300" className={inputClass} />
              </Field>
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-job-defaults',
      title: 'Job Defaults',
      description: 'Cluster-wide defaults for job execution.',
      render: () => (
        <div className="space-y-4">
          <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
            <Field label="Model" help="Default model for jobs." htmlFor="cfg-jd-model">
              <input id="cfg-jd-model" type="text" value={jdModel} onChange={(e) => setJdModel(e.target.value)} placeholder="model-name" className={monoInputClass} />
            </Field>
            <Field label="Effort" help="Default reasoning effort for jobs." htmlFor="cfg-jd-effort">
              <Select id="cfg-jd-effort" value={jdEffort} onChange={setJdEffort} options={[{ value: '', label: 'Default' }, { value: 'low', label: 'low' }, { value: 'medium', label: 'medium' }, { value: 'high', label: 'high' }, { value: 'max', label: 'max' }]} />
            </Field>
            <Field label="Proxy" help="Default proxy for jobs." htmlFor="cfg-jd-proxy">
              <input id="cfg-jd-proxy" type="text" value={jdProxy} onChange={(e) => setJdProxy(e.target.value)} placeholder="http://proxy:3128" className={monoInputClass} />
            </Field>
          </div>
          <div className="max-w-xs">
            <TriSelect id="cfg-jd-sandbox" value={jdSandbox} onChange={setJdSandbox} label="Sandbox" hint="Run jobs in a sandbox by default." effectiveDefault="Off" />
          </div>
          <div className="border border-stone-200 rounded-lg p-4 space-y-3">
            <h4 className="text-xs font-semibold text-stone-700">Hindsight</h4>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <TriSelect id="cfg-jd-hind-enabled" value={jdHindEnabled} onChange={setJdHindEnabled} label="Enabled" hint="Use Hindsight memory for jobs." effectiveDefault="Off" />
              <TriSelect id="cfg-jd-hind-turn" value={jdHindTurnSync} onChange={setJdHindTurnSync} label="Turn Sync" hint="Flush the bank after every turn." effectiveDefault="Off" />
            </div>
            <div className="grid grid-cols-1 sm:grid-cols-2 gap-4">
              <Field label="Bank" help="Default memory bank." htmlFor="cfg-jd-hind-bank">
                <input id="cfg-jd-hind-bank" type="text" value={jdHindBank} onChange={(e) => setJdHindBank(e.target.value)} placeholder="bank-name" className={monoInputClass} />
              </Field>
              <Field label="Query" help="Default query for recall." htmlFor="cfg-jd-hind-query">
                <input id="cfg-jd-hind-query" type="text" value={jdHindQuery} onChange={(e) => setJdHindQuery(e.target.value)} placeholder="query" className={monoInputClass} />
              </Field>
            </div>
          </div>
        </div>
      ),
    },
    {
      id: 'section-a2a',
      title: 'Agent-to-Agent Audit',
      description: 'Cluster-wide A2A audit logging and streaming.',
      render: () => (
        <div className="max-w-xs">
          <TriSelect id="cfg-a2a-audit" value={a2aAudit} onChange={setA2aAudit} label="Audit Enabled" hint="Record and stream A2A audit events." effectiveDefault="Off" />
        </div>
      ),
    },
  ];

  return (
    <FormShell
      kind="config"
      mode="edit"
      title="Edit Cluster Configuration"
      subtitle="Update system-wide KubeadpConfig settings (cluster singleton)."
      sections={sections}
      onSubmit={handleSubmit}
      onCancel={onCancel}
      submitLabel="Save Changes"
      isSubmitting={mutation.isPending}
      isDirty={changes.length > 0}
      changes={changes.length > 0 ? changes.map((c) => `${c} updated`) : undefined}
      submitDisabled={hasInvalidYaml}
      compact
    />
  );
}
