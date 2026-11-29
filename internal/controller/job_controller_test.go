// Copyright Contributors to the KubeOpenCode project

//go:build integration

// See suite_test.go for explanation of the "integration" build tag pattern.

package controller

import (
	"context"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

var _ = Describe("JobController", func() {
	const (
		jobNamespace = "default"
	)

	Context("When creating a Job with description", func() {
		It("Should create a Pod and update Job status", func() {
			jobName := "test-job-description"
			description := "# Test Job\n\nThis is a test job."

			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
				},
			}

			By("Creating the Job")
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job status is updated to Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking Pod is created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod has correct labels")
			Expect(createdPod.Labels).Should(HaveKeyWithValue("app", "kubeopencode"))
			Expect(createdPod.Labels).Should(HaveKeyWithValue("kubeopencode.io/job", jobName))

			By("Verifying Pod has OwnerReference pointing to Job")
			Expect(createdPod.OwnerReferences).Should(HaveLen(1))
			Expect(createdPod.OwnerReferences[0].Kind).Should(Equal("Job"))
			Expect(createdPod.OwnerReferences[0].Name).Should(Equal(jobName))

			By("Verifying OwnerReference sets blockOwnerDeletion (requires jobs/finalizers RBAC)")
			Expect(createdPod.OwnerReferences[0].BlockOwnerDeletion).ShouldNot(BeNil())
			Expect(*createdPod.OwnerReferences[0].BlockOwnerDeletion).Should(BeTrue())

			By("Verifying Pod uses default executor image (shared agent has custom command, so attach image not used)")
			Expect(createdPod.Spec.Containers).Should(HaveLen(1))
			Expect(createdPod.Spec.Containers[0].Image).Should(Equal(DefaultExecutorImage))

			By("Verifying Pod has kubeadp-init container")
			Expect(createdPod.Spec.InitContainers).ShouldNot(BeEmpty())
			Expect(createdPod.Spec.InitContainers[0].Name).Should(Equal("kubeadp-init"))
			Expect(createdPod.Spec.InitContainers[0].Image).Should(Equal(DefaultKubeadpImage))

			By("Verifying Job status has PodName set")
			Eventually(func() string {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.PodName
			}, timeout, interval).Should(Equal(podName))
			Expect(createdJob.Status.StartTime).ShouldNot(BeNil())

			By("Checking context ConfigMap is created")
			configMapName := jobName + ContextConfigMapSuffix
			configMapLookupKey := types.NamespacedName{Name: configMapName, Namespace: jobNamespace}
			createdConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, configMapLookupKey, createdConfigMap) == nil
			}, timeout, interval).Should(BeTrue())
			Expect(createdConfigMap.Data).Should(HaveKey("workspace-job.md"))
			Expect(createdConfigMap.Data["workspace-job.md"]).Should(ContainSubstring(description))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent reference", func() {
		It("Should run job-submit from the system image and use kubeadp-init for provisioning", func() {
			jobName := "test-job-agent"
			agentConfigName := "test-agent-config"
			customKubeadpImage := "custom-kubeadp:v1.0.0"
			customAttachImage := "custom-attach:v1.0.0"
			description := "# Test with Agent"

			By("Creating Agent with custom images")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentConfigName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       customKubeadpImage,
					AttachImage:        customAttachImage,
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job with Agent reference")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentConfigName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod runs job-submit from the system image (the attach image is no longer used)")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() []string {
				if err := k8sClient.Get(ctx, podLookupKey, createdPod); err != nil {
					return nil
				}
				if len(createdPod.Spec.Containers) == 0 {
					return nil
				}
				return createdPod.Spec.Containers[0].Command
			}, timeout, interval).Should(ContainElements("/kubeopencode", "job-submit"))
			Expect(createdPod.Spec.Containers[0].Image).ShouldNot(Equal(customAttachImage))

			By("Checking Pod uses the kubeadp image for the kubeadp-init container")
			Expect(createdPod.Spec.InitContainers).ShouldNot(BeEmpty())
			Expect(createdPod.Spec.InitContainers[0].Name).Should(Equal("kubeadp-init"))
			Expect(createdPod.Spec.InitContainers[0].Image).Should(Equal(customKubeadpImage))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent that has credentials", func() {
		It("Should mount credentials as env vars and files", func() {
			jobName := "test-job-creds"
			agentName := "test-workspace-creds"
			secretName := "test-secret"
			envName := "API_TOKEN"
			mountPath := "/home/agent/.ssh/id_rsa"
			description := "# Test with credentials"

			By("Creating Secret")
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      secretName,
					Namespace: jobNamespace,
				},
				Data: map[string][]byte{
					"token": []byte("secret-token-value"),
					"key":   []byte("ssh-private-key"),
				},
			}
			Expect(k8sClient.Create(ctx, secret)).Should(Succeed())

			By("Creating Agent with credentials")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					Credentials: []kubeopenv1alpha1.Credential{
						{
							Name: "api-token",
							SecretRef: kubeopenv1alpha1.SecretReference{
								Name: secretName,
								Key:  ptr.To("token"),
							},
							Env: &envName,
						},
						{
							Name: "ssh-key",
							SecretRef: kubeopenv1alpha1.SecretReference{
								Name: secretName,
								Key:  ptr.To("key"),
							},
							MountPath: &mountPath,
						},
					},
					WorkspaceDir: "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has credential env var")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, podLookupKey, createdPod); err != nil {
					return false
				}
				return len(createdPod.Spec.Containers) > 0
			}, timeout, interval).Should(BeTrue())

			var tokenEnv *corev1.EnvVar
			for _, env := range createdPod.Spec.Containers[0].Env {
				if env.Name == envName {
					tokenEnv = &env
					break
				}
			}
			Expect(tokenEnv).ShouldNot(BeNil())
			Expect(tokenEnv.ValueFrom).ShouldNot(BeNil())
			Expect(tokenEnv.ValueFrom.SecretKeyRef.Name).Should(Equal(secretName))
			Expect(tokenEnv.ValueFrom.SecretKeyRef.Key).Should(Equal("token"))

			By("Checking Pod has credential volume mount")
			var sshMount *corev1.VolumeMount
			for _, mount := range createdPod.Spec.Containers[0].VolumeMounts {
				if mount.MountPath == mountPath {
					sshMount = &mount
					break
				}
			}
			Expect(sshMount).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, secret)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent that has podSpec.labels", func() {
		It("Should apply labels to the Pod", func() {
			jobName := "test-job-labels"
			agentName := "test-workspace-labels"
			description := "# Test with podSpec.labels"

			By("Creating Agent with podSpec.labels")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					PodSpec: &kubeopenv1alpha1.AgentPodSpec{
						Labels: map[string]string{
							"network-policy": "agent-restricted",
							"team":           "platform",
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod template has custom labels")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, podLookupKey, createdPod); err != nil {
					return false
				}
				return createdPod.Labels != nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdPod.Labels).Should(HaveKeyWithValue("network-policy", "agent-restricted"))
			Expect(createdPod.Labels).Should(HaveKeyWithValue("team", "platform"))
			// Also verify base labels are still present
			Expect(createdPod.Labels).Should(HaveKeyWithValue("app", "kubeopencode"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent that has podSpec.scheduling", func() {
		It("Should apply scheduling configuration to the Pod", func() {
			jobName := "test-job-scheduling"
			agentName := "test-workspace-scheduling"
			description := "# Test with podSpec.scheduling"

			By("Creating Agent with podSpec.scheduling")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					PodSpec: &kubeopenv1alpha1.AgentPodSpec{
						Scheduling: &kubeopenv1alpha1.PodScheduling{
							NodeSelector: map[string]string{
								"kubernetes.io/os": "linux",
								"node-type":        "gpu",
							},
							Tolerations: []corev1.Toleration{
								{
									Key:      "dedicated",
									Operator: corev1.TolerationOpEqual,
									Value:    "ai-workload",
									Effect:   corev1.TaintEffectNoSchedule,
								},
							},
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has node selector")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() map[string]string {
				if err := k8sClient.Get(ctx, podLookupKey, createdPod); err != nil {
					return nil
				}
				return createdPod.Spec.NodeSelector
			}, timeout, interval).ShouldNot(BeNil())

			Expect(createdPod.Spec.NodeSelector).Should(HaveKeyWithValue("kubernetes.io/os", "linux"))
			Expect(createdPod.Spec.NodeSelector).Should(HaveKeyWithValue("node-type", "gpu"))

			By("Checking Pod has tolerations")
			// Check that our custom toleration is present (Pods may also have default tolerations)
			var foundDedicatedToleration bool
			for _, t := range createdPod.Spec.Tolerations {
				if t.Key == "dedicated" && t.Value == "ai-workload" {
					foundDedicatedToleration = true
					break
				}
			}
			Expect(foundDedicatedToleration).Should(BeTrue(), "Expected toleration for dedicated=ai-workload")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job with inline Text context", func() {
		It("Should resolve and mount Context content", func() {
			jobName := "test-job-context-inline"
			contextContent := "# Coding Standards\n\nFollow these guidelines."
			description := "Review the code"

			By("Creating Job with inline context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							Text:      contextContent,
							MountPath: "/workspace/guides/standards.md",
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking context ConfigMap is created with resolved content")
			contextConfigMapName := jobName + ContextConfigMapSuffix
			contextConfigMapLookupKey := types.NamespacedName{Name: contextConfigMapName, Namespace: jobNamespace}
			createdContextConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, contextConfigMapLookupKey, createdContextConfigMap) == nil
			}, timeout, interval).Should(BeTrue())

			// Job.md should contain description
			Expect(createdContextConfigMap.Data["workspace-job.md"]).Should(ContainSubstring(description))
			// Mounted context should be at its own key
			Expect(createdContextConfigMap.Data["workspace-guides-standards.md"]).Should(ContainSubstring(contextContent))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When creating a Job with inline ConfigMap Context without key and mountPath", func() {
		It("Should aggregate all ConfigMap keys to context file", func() {
			jobName := "test-job-configmap-all-keys"
			configMapName := "test-guides-configmap"
			description := "Review the guides"

			By("Creating ConfigMap with multiple keys")
			guidesConfigMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      configMapName,
					Namespace: jobNamespace,
				},
				Data: map[string]string{
					"style-guide.md":    "# Style Guide\n\nFollow these styles.",
					"security-guide.md": "# Security Guide\n\nFollow security practices.",
				},
			}
			Expect(k8sClient.Create(ctx, guidesConfigMap)).Should(Succeed())

			By("Creating Job with inline ConfigMap context (no mountPath)")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeConfigMap,
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name: configMapName,
								// No Key specified - should aggregate all keys
							},
							// No MountPath - should aggregate to context file
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking all ConfigMap keys are aggregated to context file")
			contextConfigMapName := jobName + ContextConfigMapSuffix
			contextConfigMapLookupKey := types.NamespacedName{Name: contextConfigMapName, Namespace: jobNamespace}
			createdContextConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, contextConfigMapLookupKey, createdContextConfigMap) == nil
			}, timeout, interval).Should(BeTrue())

			// Description should be in job.md
			jobMdContent := createdContextConfigMap.Data["workspace-job.md"]
			Expect(jobMdContent).Should(ContainSubstring(description))
			// job.md should NOT contain context
			Expect(jobMdContent).ShouldNot(ContainSubstring("<context"))

			// Context should be in context file
			contextFileContent := createdContextConfigMap.Data["workspace-.kubeopencode-context.md"]
			// Context wrapper should be present
			Expect(contextFileContent).Should(ContainSubstring("<context"))
			Expect(contextFileContent).Should(ContainSubstring("</context>"))
			// All ConfigMap keys should be wrapped in <file> tags
			Expect(contextFileContent).Should(ContainSubstring(`<file name="security-guide.md">`))
			Expect(contextFileContent).Should(ContainSubstring("# Security Guide"))
			Expect(contextFileContent).Should(ContainSubstring(`<file name="style-guide.md">`))
			Expect(contextFileContent).Should(ContainSubstring("# Style Guide"))
			Expect(contextFileContent).Should(ContainSubstring("</file>"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, guidesConfigMap)).Should(Succeed())
		})
	})

	Context("When creating a Job with inline Text context without mountPath", func() {
		It("Should append context to context file with XML tags", func() {
			jobName := "test-job-context-aggregate"
			contextContent := "# Security Guidelines\n\nFollow security best practices."
			description := "Review security compliance"

			By("Creating Job with inline Text context (no mountPath)")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeText,
							Text: contextContent,
							// No MountPath - should be appended to context file
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking context is appended to context file with XML tags")
			contextConfigMapName := jobName + ContextConfigMapSuffix
			contextConfigMapLookupKey := types.NamespacedName{Name: contextConfigMapName, Namespace: jobNamespace}
			createdContextConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, contextConfigMapLookupKey, createdContextConfigMap) == nil
			}, timeout, interval).Should(BeTrue())

			// Description should be in job.md
			jobMdContent := createdContextConfigMap.Data["workspace-job.md"]
			Expect(jobMdContent).Should(ContainSubstring(description))
			// job.md should NOT contain context
			Expect(jobMdContent).ShouldNot(ContainSubstring("<context"))

			// Context should be in context file
			contextFileContent := createdContextConfigMap.Data["workspace-.kubeopencode-context.md"]
			Expect(contextFileContent).Should(ContainSubstring("<context"))
			Expect(contextFileContent).Should(ContainSubstring(contextContent))
			Expect(contextFileContent).Should(ContainSubstring("</context>"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent that has inline contexts", func() {
		It("Should merge agent contexts with job contexts in context file", func() {
			jobName := "test-job-agent-contexts"
			agentName := "test-agent-with-contexts"
			agentContextContent := "# Agent Guidelines\n\nThese are default guidelines."
			jobContextContent := "# Job Guidelines\n\nThese are job-specific guidelines."
			description := "Do the job"

			By("Creating Agent with inline context")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeText,
							Text: agentContextContent,
							// No mountPath - should be appended to context file
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job with inline context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeText,
							Text: jobContextContent,
							// No mountPath - should be appended to context file
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking context ConfigMap contains both contexts")
			contextConfigMapName := jobName + ContextConfigMapSuffix
			contextConfigMapLookupKey := types.NamespacedName{Name: contextConfigMapName, Namespace: jobNamespace}
			createdContextConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, contextConfigMapLookupKey, createdContextConfigMap) == nil
			}, timeout, interval).Should(BeTrue())

			// Description should be in job.md
			jobMdContent := createdContextConfigMap.Data["workspace-job.md"]
			Expect(jobMdContent).Should(ContainSubstring(description))
			// job.md should NOT contain context
			Expect(jobMdContent).ShouldNot(ContainSubstring(agentContextContent))
			Expect(jobMdContent).ShouldNot(ContainSubstring(jobContextContent))

			// Both contexts should be in context file
			contextFileContent := createdContextConfigMap.Data["workspace-.kubeopencode-context.md"]
			Expect(contextFileContent).Should(ContainSubstring(agentContextContent))
			Expect(contextFileContent).Should(ContainSubstring(jobContextContent))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When a Job's Pod completes successfully", func() {
		It("Should update Job status to Completed", func() {
			jobName := "test-job-success"
			description := "# Success test"

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Simulating Pod success")
			createdPod.Status.Phase = corev1.PodSucceeded
			Expect(k8sClient.Status().Update(ctx, createdPod)).Should(Succeed())

			By("Checking Job status is Completed")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobLookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Checking CompletionTime is set")
			finalJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobLookupKey, finalJob)).Should(Succeed())
			Expect(finalJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When a Job's Pod fails", func() {
		It("Should update Job status to Failed", func() {
			jobName := "test-job-failure"
			description := "# Failure test"

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Simulating Pod failure")
			createdPod.Status.Phase = corev1.PodFailed
			Expect(k8sClient.Status().Update(ctx, createdPod)).Should(Succeed())

			By("Checking Job status is Failed")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobLookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseFailed))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When Agent has maxConcurrentJobs set", func() {
		It("Should queue Jobs when at capacity", func() {
			agentName := "test-agent-concurrency"
			maxConcurrent := int32(1)
			description1 := "# Job 1"
			description2 := "# Job 2"

			By("Creating Agent with maxConcurrentJobs=1")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					MaxConcurrentJobs:  &maxConcurrent,
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-concurrent-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: "test-job-concurrent-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Verifying first Job has agent label")
			job1Updated := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job1LookupKey, job1Updated)).Should(Succeed())
			Expect(job1Updated.Labels).Should(HaveKeyWithValue(AgentLabelKey, agentName))

			By("Creating second Job")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-concurrent-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Checking second Job is Queued")
			job2LookupKey := types.NamespacedName{Name: "test-job-concurrent-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Verifying second Job has Queued condition")
			job2Updated := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job2LookupKey, job2Updated)).Should(Succeed())
			Expect(job2Updated.Labels).Should(HaveKeyWithValue(AgentLabelKey, agentName))

			// Check for Queued condition
			var queuedCondition *metav1.Condition
			for i := range job2Updated.Status.Conditions {
				if job2Updated.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeQueued {
					queuedCondition = &job2Updated.Status.Conditions[i]
					break
				}
			}
			Expect(queuedCondition).ShouldNot(BeNil())
			Expect(queuedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(queuedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonAgentAtCapacity))

			By("Simulating first Job completion")
			pod1Name := fmt.Sprintf("%s-pod", "test-job-concurrent-1")
			pod1LookupKey := types.NamespacedName{Name: pod1Name, Namespace: jobNamespace}
			pod1 := &corev1.Pod{}
			Expect(k8sClient.Get(ctx, pod1LookupKey, pod1)).Should(Succeed())
			pod1.Status.Phase = corev1.PodSucceeded
			Expect(k8sClient.Status().Update(ctx, pod1)).Should(Succeed())

			By("Waiting for first Job to complete")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Checking second Job transitions to Running")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should allow unlimited Jobs when maxConcurrentJobs is 0", func() {
			agentName := "test-agent-unlimited"
			maxConcurrent := int32(0) // 0 means unlimited
			description1 := "# Job 1"
			description2 := "# Job 2"

			By("Creating Agent with maxConcurrentJobs=0 (unlimited)")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					MaxConcurrentJobs:  &maxConcurrent,
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-unlimited-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: "test-job-unlimited-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating second Job")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-unlimited-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Checking second Job is also Running (not Queued)")
			job2LookupKey := types.NamespacedName{Name: "test-job-unlimited-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should allow unlimited Jobs when maxConcurrentJobs is not set", func() {
			agentName := "test-agent-no-limit"
			description1 := "# Job 1"
			description2 := "# Job 2"

			By("Creating Agent without maxConcurrentJobs (nil)")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					// MaxConcurrentJobs not set (nil)
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-nolimit-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: "test-job-nolimit-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating second Job")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-nolimit-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Checking second Job is also Running (not Queued)")
			job2LookupKey := types.NamespacedName{Name: "test-job-nolimit-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When stopping a Running Job via annotation", func() {
		It("Should delete Pod and set Job status to Completed with Stopped condition", func() {
			jobName := "test-job-stop"
			agentName := "test-agent-stop"
			description := "# Stop test"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to be Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobLookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking Pod is created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Adding stop annotation to Job")
			currentJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobLookupKey, currentJob)).Should(Succeed())
			if currentJob.Annotations == nil {
				currentJob.Annotations = make(map[string]string)
			}
			currentJob.Annotations[AnnotationStop] = "true"
			Expect(k8sClient.Update(ctx, currentJob)).Should(Succeed())

			By("Checking Job status is Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobLookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Checking Pod is deleted")
			// Pod should be deleted when stop annotation is set
			Eventually(func() bool {
				deletedPod := &corev1.Pod{}
				err := k8sClient.Get(ctx, podLookupKey, deletedPod)
				return err != nil // Pod should not be found
			}, timeout, interval).Should(BeTrue())

			By("Checking Job has Stopped condition")
			finalJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobLookupKey, finalJob)).Should(Succeed())

			var stoppedCondition *metav1.Condition
			for i := range finalJob.Status.Conditions {
				if finalJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeStopped {
					stoppedCondition = &finalJob.Status.Conditions[i]
					break
				}
			}
			Expect(stoppedCondition).ShouldNot(BeNil())
			Expect(stoppedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(stoppedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonUserStopped))

			By("Checking CompletionTime is set")
			Expect(finalJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When stopping a Queued Job via annotation", func() {
		It("Should set Job status to Completed with Stopped condition without creating Pod", func() {
			jobName := "test-job-stop-queued"
			agentName := "test-agent-stop-queued"
			description1 := "# First job (will run)"
			description2 := "# Second job (will be queued then stopped)"
			maxConcurrent := int32(1)

			By("Creating Agent with maxConcurrentJobs=1")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					MaxConcurrentJobs:  &maxConcurrent,
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job to occupy the slot")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName + "-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: jobName + "-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating second Job (will be queued)")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName + "-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Waiting for second Job to be Queued")
			job2LookupKey := types.NamespacedName{Name: jobName + "-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Adding stop annotation to queued Job")
			currentJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job2LookupKey, currentJob)).Should(Succeed())
			if currentJob.Annotations == nil {
				currentJob.Annotations = make(map[string]string)
			}
			currentJob.Annotations[AnnotationStop] = "true"
			Expect(k8sClient.Update(ctx, currentJob)).Should(Succeed())

			By("Checking queued Job status is Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Checking Job has Stopped condition")
			finalJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job2LookupKey, finalJob)).Should(Succeed())

			var stoppedCondition *metav1.Condition
			for i := range finalJob.Status.Conditions {
				if finalJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeStopped {
					stoppedCondition = &finalJob.Status.Conditions[i]
					break
				}
			}
			Expect(stoppedCondition).ShouldNot(BeNil())
			Expect(stoppedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(stoppedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonUserStopped))
			Expect(stoppedCondition.Message).Should(ContainSubstring("queued"))

			By("Checking CompletionTime is set")
			Expect(finalJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Checking no Pod was created for the stopped Job")
			podName := fmt.Sprintf("%s-2-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			pod := &corev1.Pod{}
			err := k8sClient.Get(ctx, podLookupKey, pod)
			Expect(err).Should(HaveOccurred()) // Pod should not exist

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Context validation", func() {
		It("Should fail when inline Git context has no mountPath", func() {
			description := "Test inline Git validation"

			By("Creating Job with inline Git context without mountPath")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-inline-git-no-mountpath",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeGit,
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/example/repo",
							},
							// No MountPath - should be rejected by CRD CEL validation
						},
					},
				},
			}

			By("Verifying CRD validation rejects the Job")
			err := k8sClient.Create(ctx, job)
			Expect(err).Should(HaveOccurred())
			Expect(err.Error()).Should(ContainSubstring("mountPath"))
		})

		It("Should fail when multiple contexts use same mountPath", func() {
			jobName := "test-job-mountpath-conflict"
			description := "Test mountPath conflict detection"
			conflictPath := "/workspace/config.yaml"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "agent-mountpath-conflict",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-agent:v1.0.0",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job with two inline contexts with same mountPath")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agent.Name},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							Text:      "content from context 1",
							MountPath: conflictPath,
						},
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							Text:      "content from context 2",
							MountPath: conflictPath, // Same path - should fail
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job status is Failed with conflict error")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseFailed))

			By("Verifying error message mentions mount path conflict")
			var readyCondition *metav1.Condition
			for i := range createdJob.Status.Conditions {
				if createdJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeReady {
					readyCondition = &createdJob.Status.Conditions[i]
					break
				}
			}
			Expect(readyCondition).ShouldNot(BeNil())
			Expect(readyCondition.Message).Should(ContainSubstring("mount path conflict"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should succeed when inline Git context has mountPath specified", func() {
			jobName := "test-job-inline-git-with-mountpath"
			description := "Test inline Git with mountPath"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "agent-inline-git-valid",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-agent:v1.0.0",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job with inline Git context with mountPath")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agent.Name},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeGit,
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/example/repo",
							},
							MountPath: "/workspace/my-repo", // Has mountPath - should succeed
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job status is Running (not Failed)")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Runtime Context", func() {
		It("should inject RuntimeSystemPrompt when inline Runtime context is used", func() {
			ctx := context.Background()
			jobName := "job-runtime-context-inline"
			jobNamespace := "default"
			agentName := "agent-runtime-inline"
			description := "Test job with Runtime context"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-agent:v1.0.0",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job with inline Runtime context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:    kubeopenv1alpha1.ContextTypeRuntime,
							Runtime: &kubeopenv1alpha1.RuntimeContext{},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job transitions to Running phase")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking context ConfigMap contains RuntimeSystemPrompt")
			cmName := jobName + "-context"
			cmLookupKey := types.NamespacedName{Name: cmName, Namespace: jobNamespace}
			cm := &corev1.ConfigMap{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, cmLookupKey, cm); err != nil {
					return false
				}
				return cm.Data != nil
			}, timeout, interval).Should(BeTrue())

			// Verify ConfigMap contains RuntimeSystemPrompt content in context file
			// Runtime context (like all contexts without mountPath) goes to context file
			contextFileContent, exists := cm.Data["workspace-.kubeopencode-context.md"]
			Expect(exists).To(BeTrue(), "workspace-.kubeopencode-context.md key should exist in ConfigMap")
			Expect(contextFileContent).To(ContainSubstring("KubeOpenCode Runtime Context"))
			Expect(contextFileContent).To(ContainSubstring("JOB_NAME"))
			Expect(contextFileContent).To(ContainSubstring("JOB_NAMESPACE"))
			Expect(contextFileContent).To(ContainSubstring("kubectl get job"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent that has OpenCode config", func() {
		It("Should set OPENCODE_CONFIG env var and mount config file", func() {
			agentName := "agent-with-config"
			jobName := "test-job-with-config"
			description := "Test job with config"

			configJSON := `{"model": "google/gemini-2.5-pro", "small_model": "google/gemini-2.5-flash"}`

			// Create Agent with Config
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-opencode:latest",
					ExecutorImage:      "test-executor:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
					Config:             &runtime.RawExtension{Raw: []byte(configJSON)},
				},
			}
			createReadyAgent(ctx, agent)

			// Create Job referencing the Agent
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod is created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying OPENCODE_CONFIG env var is set")
			agentContainer := createdPod.Spec.Containers[0]
			var foundOpenCodeConfigEnv bool
			for _, env := range agentContainer.Env {
				if env.Name == OpenCodeConfigEnvVar {
					Expect(env.Value).Should(Equal(OpenCodeConfigPath))
					foundOpenCodeConfigEnv = true
					break
				}
			}
			Expect(foundOpenCodeConfigEnv).Should(BeTrue(), "OPENCODE_CONFIG env var should be set")

			By("Verifying context-init container mounts /tools volume")
			var contextInitContainer *corev1.Container
			for i, initC := range createdPod.Spec.InitContainers {
				if initC.Name == "context-init" {
					contextInitContainer = &createdPod.Spec.InitContainers[i]
					break
				}
			}
			Expect(contextInitContainer).ShouldNot(BeNil(), "context-init container should exist")

			var hasToolsMount bool
			for _, vm := range contextInitContainer.VolumeMounts {
				if vm.Name == ToolsVolumeName && vm.MountPath == ToolsMountPath {
					hasToolsMount = true
					break
				}
			}
			Expect(hasToolsMount).Should(BeTrue(), "context-init should mount /tools volume for config")

			By("Verifying ConfigMap contains config content")
			configMapName := jobName + ContextConfigMapSuffix
			configMapLookupKey := types.NamespacedName{Name: configMapName, Namespace: jobNamespace}
			createdConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, configMapLookupKey, createdConfigMap) == nil
			}, timeout, interval).Should(BeTrue())
			expectedConfigKey := sanitizeConfigMapKey(OpenCodeConfigPath)
			Expect(createdConfigMap.Data).Should(HaveKey(expectedConfigKey))
			Expect(createdConfigMap.Data[expectedConfigKey]).Should(MatchJSON(configJSON))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should reject invalid JSON in config at API level", func() {
			agentName := "agent-invalid-config"

			// With runtime.RawExtension, the API server validates JSON at admission time.
			// Invalid JSON is rejected before it reaches the controller.
			invalidConfigJSON := `{"model": "google/gemini-2.5-pro", invalid json}`
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-opencode:latest",
					ExecutorImage:      "test-executor:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
					Config:             &runtime.RawExtension{Raw: []byte(invalidConfigJSON)},
				},
			}
			err := k8sClient.Create(ctx, agent)
			Expect(err).Should(HaveOccurred(), "API server should reject invalid JSON in config")
		})
	})

	Context("When creating a Job with Agent that has Skills", func() {
		It("Should create git-init containers for skills and inject skills.paths into config", func() {
			agentName := "agent-with-skills"
			jobName := "test-job-with-skills"
			description := "Test job with skills"

			// Create Agent with Skills (and no explicit config)
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-opencode:latest",
					ExecutorImage:      "test-executor:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
					Skills: []kubeopenv1alpha1.SkillSource{
						{
							Name: "my-skills",
							Git: &kubeopenv1alpha1.GitSkillSource{
								Repository: "https://github.com/anthropics/skills.git",
								Ref:        "main",
								Path:       "skills/",
								Names:      []string{"frontend-design", "webapp-testing"},
							},
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			// Create Job referencing the Agent
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod is created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying git-init container exists for skills")
			var foundGitInit bool
			for _, initC := range createdPod.Spec.InitContainers {
				if initC.Name == "git-init-0" {
					foundGitInit = true
					// Verify it clones the skills repo
					var hasRepoEnv bool
					for _, env := range initC.Env {
						if env.Name == "GIT_REPO" && env.Value == "https://github.com/anthropics/skills.git" {
							hasRepoEnv = true
							break
						}
					}
					Expect(hasRepoEnv).Should(BeTrue(), "git-init should have GIT_REPO for skills repo")
					break
				}
			}
			Expect(foundGitInit).Should(BeTrue(), "git-init container for skills should exist")

			By("Verifying OPENCODE_CONFIG env var is set (auto-created for skills)")
			agentContainer := createdPod.Spec.Containers[0]
			var foundOpenCodeConfigEnv bool
			for _, env := range agentContainer.Env {
				if env.Name == OpenCodeConfigEnvVar {
					Expect(env.Value).Should(Equal(OpenCodeConfigPath))
					foundOpenCodeConfigEnv = true
					break
				}
			}
			Expect(foundOpenCodeConfigEnv).Should(BeTrue(), "OPENCODE_CONFIG env var should be auto-set for skills")

			By("Verifying ConfigMap contains injected skills.paths config")
			configMapName := jobName + ContextConfigMapSuffix
			configMapLookupKey := types.NamespacedName{Name: configMapName, Namespace: jobNamespace}
			createdConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, configMapLookupKey, createdConfigMap) == nil
			}, timeout, interval).Should(BeTrue())
			expectedConfigKey := sanitizeConfigMapKey(OpenCodeConfigPath)
			Expect(createdConfigMap.Data).Should(HaveKey(expectedConfigKey))
			configContent := createdConfigMap.Data[expectedConfigKey]
			Expect(configContent).Should(ContainSubstring("skills"))
			Expect(configContent).Should(ContainSubstring("/skills/my-skills/frontend-design"))
			Expect(configContent).Should(ContainSubstring("/skills/my-skills/webapp-testing"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should merge skills.paths with existing config", func() {
			agentName := "agent-skills-with-config"
			jobName := "test-job-skills-config"
			description := "Test job with skills and config"

			configJSON := `{"model":"claude","permission":{"allow":["*"]}}`

			// Create Agent with both Skills and Config
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					AgentImage:         "test-opencode:latest",
					ExecutorImage:      "test-executor:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
					Config:             &runtime.RawExtension{Raw: []byte(configJSON)},
					Skills: []kubeopenv1alpha1.SkillSource{
						{
							Name: "tools",
							Git: &kubeopenv1alpha1.GitSkillSource{
								Repository: "https://github.com/org/tools.git",
							},
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			// Create Job
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					Description: &description,
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking ConfigMap has merged config")
			configMapName := jobName + ContextConfigMapSuffix
			configMapLookupKey := types.NamespacedName{Name: configMapName, Namespace: jobNamespace}
			createdConfigMap := &corev1.ConfigMap{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, configMapLookupKey, createdConfigMap) == nil
			}, timeout, interval).Should(BeTrue())
			expectedConfigKey := sanitizeConfigMapKey(OpenCodeConfigPath)
			Expect(createdConfigMap.Data).Should(HaveKey(expectedConfigKey))
			configContent := createdConfigMap.Data[expectedConfigKey]
			// Original config fields preserved
			Expect(configContent).Should(ContainSubstring(`"model"`))
			Expect(configContent).Should(ContainSubstring(`"permission"`))
			// Skills.paths injected
			Expect(configContent).Should(ContainSubstring("/skills/tools"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Job Cleanup", func() {
		It("Should delete Job after TTL expires", func() {
			jobName := "test-job-ttl-cleanup"
			agentName := "test-agent-ttl-cleanup"
			description := "Test TTL cleanup"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating cluster-scoped KubeOpenCodeConfig with TTL cleanup")
			ttlSeconds := int32(2) // 2 seconds for quick test
			config := &kubeopenv1alpha1.KubeOpenCodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster", // Singleton name following OpenShift convention
				},
				Spec: kubeopenv1alpha1.KubeOpenCodeConfigSpec{
					Cleanup: &kubeopenv1alpha1.CleanupConfig{
						TTLSecondsAfterFinished: &ttlSeconds,
					},
				},
			}
			Expect(k8sClient.Create(ctx, config)).Should(Succeed())

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to be Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Simulating Pod completion")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			createdPod.Status.Phase = corev1.PodSucceeded
			createdPod.Status.ContainerStatuses = []corev1.ContainerStatus{
				{
					Name: "agent",
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode: 0,
						},
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, createdPod)).Should(Succeed())

			By("Waiting for Job to be Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Waiting for Job to be deleted due to TTL")
			Eventually(func() bool {
				err := k8sClient.Get(ctx, jobLookupKey, createdJob)
				return err != nil // Job should be deleted (NotFound)
			}, timeout, interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, config)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should not delete Job when no cleanup is configured", func() {
			jobName := "test-job-no-cleanup"
			agentName := "test-agent-no-cleanup"
			description := "Test no cleanup"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job without KubeOpenCodeConfig")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to be Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Simulating Pod completion")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			createdPod.Status.Phase = corev1.PodSucceeded
			createdPod.Status.ContainerStatuses = []corev1.ContainerStatus{
				{
					Name: "agent",
					State: corev1.ContainerState{
						Terminated: &corev1.ContainerStateTerminated{
							ExitCode: 0,
						},
					},
				},
			}
			Expect(k8sClient.Status().Update(ctx, createdPod)).Should(Succeed())

			By("Waiting for Job to be Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Job still exists after waiting")
			// Wait a bit and verify Job is not deleted
			Consistently(func() bool {
				err := k8sClient.Get(ctx, jobLookupKey, createdJob)
				return err == nil // Job should still exist
			}, "3s", interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			// Wait for Job to be fully deleted (finalizer processed)
			Eventually(func() bool {
				err := k8sClient.Get(ctx, jobLookupKey, &kubeopenv1alpha1.Job{})
				return apierrors.IsNotFound(err)
			}, timeout, interval).Should(BeTrue())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should delete oldest Jobs when retention limit is exceeded", func() {
			agentName := "test-agent-retention"
			description := "Test retention cleanup"

			By("Creating Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating cluster-scoped KubeOpenCodeConfig with retention limit of 2")
			maxRetained := int32(2)
			config := &kubeopenv1alpha1.KubeOpenCodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: "cluster", // Singleton name following OpenShift convention
				},
				Spec: kubeopenv1alpha1.KubeOpenCodeConfigSpec{
					Cleanup: &kubeopenv1alpha1.CleanupConfig{
						MaxRetainedJobs: &maxRetained,
					},
				},
			}
			Expect(k8sClient.Create(ctx, config)).Should(Succeed())

			By("Creating and completing 3 Jobs")
			jobNames := []string{"test-job-retention-1", "test-job-retention-2", "test-job-retention-3"}
			for _, jobName := range jobNames {
				job := &kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      jobName,
						Namespace: jobNamespace,
					},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
						Description: &description,
					},
				}
				Expect(k8sClient.Create(ctx, job)).Should(Succeed())

				// Wait for Job to be Running
				jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
				createdJob := &kubeopenv1alpha1.Job{}
				Eventually(func() kubeopenv1alpha1.JobPhase {
					if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
						return ""
					}
					return createdJob.Status.Phase
				}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

				// Simulate Pod completion
				podName := fmt.Sprintf("%s-pod", jobName)
				podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
				createdPod := &corev1.Pod{}
				Eventually(func() bool {
					return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
				}, timeout, interval).Should(BeTrue())

				createdPod.Status.Phase = corev1.PodSucceeded
				createdPod.Status.ContainerStatuses = []corev1.ContainerStatus{
					{
						Name: "agent",
						State: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{
								ExitCode: 0,
							},
						},
					},
				}
				Expect(k8sClient.Status().Update(ctx, createdPod)).Should(Succeed())

				// Wait for Job to be Completed
				Eventually(func() kubeopenv1alpha1.JobPhase {
					if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
						return ""
					}
					return createdJob.Status.Phase
				}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))
			}

			By("Waiting for retention limit to reduce Jobs to 2")
			// One of the Jobs should be deleted, leaving exactly 2
			Eventually(func() int {
				count := 0
				for _, jobName := range jobNames {
					jobKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
					job := &kubeopenv1alpha1.Job{}
					if err := k8sClient.Get(ctx, jobKey, job); err == nil {
						// Only count if not being deleted (no deletion timestamp)
						if job.DeletionTimestamp == nil {
							count++
						}
					}
				}
				return count
			}, timeout, interval).Should(Equal(2))

			By("Verifying exactly 2 Jobs remain")
			remainingCount := 0
			for _, jobName := range jobNames {
				jobKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
				job := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, job); err == nil && job.DeletionTimestamp == nil {
					remainingCount++
				}
			}
			Expect(remainingCount).To(Equal(2))

			By("Cleaning up")
			for _, jobName := range jobNames {
				job := &kubeopenv1alpha1.Job{}
				jobKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
				if err := k8sClient.Get(ctx, jobKey, job); err == nil {
					Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
				}
			}
			// Wait for all Jobs to be fully deleted
			for _, jobName := range jobNames {
				jobKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
				Eventually(func() bool {
					err := k8sClient.Get(ctx, jobKey, &kubeopenv1alpha1.Job{})
					return apierrors.IsNotFound(err)
				}, timeout, interval).Should(BeTrue())
			}
			Expect(k8sClient.Delete(ctx, config)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When Agent has quota configured", func() {
		It("Should queue Jobs when quota is exceeded", func() {
			agentName := "test-agent-quota"
			maxJobStarts := int32(2)
			windowSeconds := int32(60)
			description1 := "# Job 1"
			description2 := "# Job 2"
			description3 := "# Job 3"

			By("Creating Agent with quota: maxJobStarts=2, windowSeconds=60")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Quota: &kubeopenv1alpha1.QuotaConfig{
						MaxJobStarts:  maxJobStarts,
						WindowSeconds: windowSeconds,
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-quota-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: "test-job-quota-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating second Job")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-quota-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Waiting for second Job to be Running")
			job2LookupKey := types.NamespacedName{Name: "test-job-quota-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating third Job (should exceed quota)")
			job3 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-quota-3",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description3,
				},
			}
			Expect(k8sClient.Create(ctx, job3)).Should(Succeed())

			By("Checking third Job is Queued due to quota")
			job3LookupKey := types.NamespacedName{Name: "test-job-quota-3", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job3LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Verifying third Job has Queued condition with QuotaExceeded reason")
			job3Updated := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job3LookupKey, job3Updated)).Should(Succeed())

			var queuedCondition *metav1.Condition
			for i := range job3Updated.Status.Conditions {
				if job3Updated.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeQueued {
					queuedCondition = &job3Updated.Status.Conditions[i]
					break
				}
			}
			Expect(queuedCondition).ShouldNot(BeNil())
			Expect(queuedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(queuedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonQuotaExceeded))

			By("Verifying Agent has JobStartHistory populated")
			agentLookupKey := types.NamespacedName{Name: agentName, Namespace: jobNamespace}
			agentUpdated := &kubeopenv1alpha1.Agent{}
			Expect(k8sClient.Get(ctx, agentLookupKey, agentUpdated)).Should(Succeed())
			Expect(len(agentUpdated.Status.JobStartHistory)).Should(Equal(2))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job3)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should work with both maxConcurrentJobs and quota", func() {
			agentName := "test-agent-quota-capacity"
			maxConcurrent := int32(1)
			maxJobStarts := int32(5)
			windowSeconds := int32(60)
			description1 := "# Job 1"
			description2 := "# Job 2"

			By("Creating Agent with maxConcurrentJobs=1 and quota: maxJobStarts=5")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					MaxConcurrentJobs:  &maxConcurrent,
					Quota: &kubeopenv1alpha1.QuotaConfig{
						MaxJobStarts:  maxJobStarts,
						WindowSeconds: windowSeconds,
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating first Job")
			job1 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-both-limits-1",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description1,
				},
			}
			Expect(k8sClient.Create(ctx, job1)).Should(Succeed())

			By("Waiting for first Job to be Running")
			job1LookupKey := types.NamespacedName{Name: "test-job-both-limits-1", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job1LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Creating second Job (should be queued due to capacity, not quota)")
			job2 := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-both-limits-2",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description2,
				},
			}
			Expect(k8sClient.Create(ctx, job2)).Should(Succeed())

			By("Checking second Job is Queued due to capacity")
			job2LookupKey := types.NamespacedName{Name: "test-job-both-limits-2", Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, job2LookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Verifying second Job is queued due to capacity (not quota)")
			job2Updated := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, job2LookupKey, job2Updated)).Should(Succeed())

			var queuedCondition *metav1.Condition
			for i := range job2Updated.Status.Conditions {
				if job2Updated.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeQueued {
					queuedCondition = &job2Updated.Status.Conditions[i]
					break
				}
			}
			Expect(queuedCondition).ShouldNot(BeNil())
			Expect(queuedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(queuedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonAgentAtCapacity))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job1)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, job2)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should record Job start in Agent status when quota is configured", func() {
			agentName := "test-agent-quota-record"
			jobName := "test-job-quota-record"
			maxJobStarts := int32(5)
			windowSeconds := int32(60)
			description := "# Test quota recording"

			By("Creating Agent with quota configured")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Quota: &kubeopenv1alpha1.QuotaConfig{
						MaxJobStarts:  maxJobStarts,
						WindowSeconds: windowSeconds,
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to be Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobLookupKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking Agent status has Job start record")
			agentLookupKey := types.NamespacedName{Name: agentName, Namespace: jobNamespace}
			Eventually(func() int {
				updatedAgent := &kubeopenv1alpha1.Agent{}
				if err := k8sClient.Get(ctx, agentLookupKey, updatedAgent); err != nil {
					return 0
				}
				return len(updatedAgent.Status.JobStartHistory)
			}, timeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying the Job start record contains correct job info")
			updatedAgent := &kubeopenv1alpha1.Agent{}
			Expect(k8sClient.Get(ctx, agentLookupKey, updatedAgent)).Should(Succeed())

			found := false
			for _, record := range updatedAgent.Status.JobStartHistory {
				if record.JobName == jobName && record.JobNamespace == jobNamespace {
					found = true
					Expect(record.StartTime.IsZero()).Should(BeFalse())
					break
				}
			}
			Expect(found).Should(BeTrue(), "Job start record should exist in Agent status")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Custom agent command", func() {
		It("Should use custom command when specified", func() {
			agentName := "test-agent-custom-cmd"
			jobName := "test-job-custom-cmd"
			description := "Test custom command"

			By("Creating Agent with custom command")
			customCmd := []string{"sh", "-c", "/tools/opencode run --format json \"$(cat /workspace/job.md)\""}
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Command:            customCmd,
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod uses custom command")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			Expect(createdPod.Spec.Containers[0].Command).Should(Equal(customCmd))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should use default command when not specified", func() {
			agentName := "test-agent-default-cmd"
			jobName := "test-job-default-cmd"
			description := "Test default command"

			By("Creating Agent without command (should use default)")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					// Command is not specified
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod uses default command")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Default command should contain opencode run
			Expect(len(createdPod.Spec.Containers[0].Command)).Should(BeNumerically(">", 0))
			// Verify it's the default command pattern (sh -c "...")
			Expect(createdPod.Spec.Containers[0].Command[0]).Should(Equal("sh"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Pod resource requirements", func() {
		It("Should apply resource requests and limits to agent container", func() {
			agentName := "test-agent-resources"
			jobName := "test-job-resources"
			description := "Test resource requirements"

			By("Creating Agent with resource requirements")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					PodSpec: &kubeopenv1alpha1.AgentPodSpec{
						Resources: &corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("500m"),
								corev1.ResourceMemory: resource.MustParse("512Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("2"),
								corev1.ResourceMemory: resource.MustParse("2Gi"),
							},
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has resource requirements")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			container := createdPod.Spec.Containers[0]
			Expect(container.Resources.Requests.Cpu().String()).Should(Equal("500m"))
			Expect(container.Resources.Requests.Memory().String()).Should(Equal("512Mi"))
			Expect(container.Resources.Limits.Cpu().String()).Should(Equal("2"))
			Expect(container.Resources.Limits.Memory().String()).Should(Equal("2Gi"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Credentials - Entire Secret as environment variables", func() {
		It("Should expose all Secret keys as environment variables when no key is specified", func() {
			jobName := "test-job-entire-secret-env"
			agentName := "test-agent-entire-secret-env"
			secretName := "test-entire-secret-env"
			description := "Test entire secret as env vars"

			By("Creating Secret with multiple keys")
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      secretName,
					Namespace: jobNamespace,
				},
				Data: map[string][]byte{
					"API_KEY":    []byte("api-key-value"),
					"API_SECRET": []byte("api-secret-value"),
				},
			}
			Expect(k8sClient.Create(ctx, secret)).Should(Succeed())

			By("Creating Agent with credential referencing entire Secret (no key)")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Credentials: []kubeopenv1alpha1.Credential{
						{
							Name: "api-credentials",
							SecretRef: kubeopenv1alpha1.SecretReference{
								Name: secretName,
								// Key is not specified - entire Secret becomes env vars
							},
							// No MountPath, no Env - all keys become env vars
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has all Secret keys as environment variables")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Check for envFrom with secretRef
			container := createdPod.Spec.Containers[0]
			var foundSecretEnvFrom bool
			for _, envFrom := range container.EnvFrom {
				if envFrom.SecretRef != nil && envFrom.SecretRef.Name == secretName {
					foundSecretEnvFrom = true
					break
				}
			}
			Expect(foundSecretEnvFrom).Should(BeTrue(), "Expected envFrom with secretRef for entire secret")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, secret)).Should(Succeed())
		})

		It("Should mount entire Secret as directory when mountPath is specified", func() {
			jobName := "test-job-entire-secret-dir"
			agentName := "test-agent-entire-secret-dir"
			secretName := "test-entire-secret-dir"
			mountPath := "/etc/credentials"
			description := "Test entire secret as directory"

			By("Creating Secret with multiple keys")
			secret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      secretName,
					Namespace: jobNamespace,
				},
				Data: map[string][]byte{
					"ca.crt":     []byte("ca-cert-data"),
					"client.crt": []byte("client-cert-data"),
					"client.key": []byte("client-key-data"),
				},
			}
			Expect(k8sClient.Create(ctx, secret)).Should(Succeed())

			By("Creating Agent with credential referencing entire Secret with mountPath")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent",
					WorkspaceDir:       "/workspace",
					Credentials: []kubeopenv1alpha1.Credential{
						{
							Name: "tls-certs",
							SecretRef: kubeopenv1alpha1.SecretReference{
								Name: secretName,
								// Key is not specified - entire Secret
							},
							MountPath: &mountPath, // Mount as directory
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has Secret mounted as directory")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Check for volume mount at mountPath
			container := createdPod.Spec.Containers[0]
			var foundMount bool
			for _, vm := range container.VolumeMounts {
				if vm.MountPath == mountPath {
					foundMount = true
					break
				}
			}
			Expect(foundMount).Should(BeTrue(), "Expected volume mount at %s", mountPath)

			// Check for corresponding secret volume
			var foundSecretVolume bool
			for _, vol := range createdPod.Spec.Volumes {
				if vol.Secret != nil && vol.Secret.SecretName == secretName {
					foundSecretVolume = true
					break
				}
			}
			Expect(foundSecretVolume).Should(BeTrue(), "Expected secret volume for %s", secretName)

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, secret)).Should(Succeed())
		})
	})

	Context("ConfigMap Context directory mount", func() {
		It("Should mount entire ConfigMap as directory when key is not specified and mountPath is set", func() {
			jobName := "test-job-configmap-dir"
			configMapName := "test-configmap-dir"
			mountPath := "/workspace/config"
			description := "Test ConfigMap directory mount"

			By("Creating ConfigMap with multiple keys")
			configMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      configMapName,
					Namespace: jobNamespace,
				},
				Data: map[string]string{
					"config.yaml":   "key: value\nenabled: true",
					"settings.json": `{"setting": "value"}`,
					"readme.txt":    "This is a readme file",
				},
			}
			Expect(k8sClient.Create(ctx, configMap)).Should(Succeed())

			By("Creating Job with ConfigMap context (no key, with mountPath)")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeConfigMap,
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name: configMapName,
								// Key is not specified - mount entire ConfigMap
							},
							MountPath: mountPath, // Mount as directory
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Pod has ConfigMap volume for directory mount")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Check for ConfigMap volume (used by context-init to copy to workspace)
			var foundConfigMapVolume bool
			for _, vol := range createdPod.Spec.Volumes {
				if vol.ConfigMap != nil && vol.ConfigMap.Name == configMapName {
					foundConfigMapVolume = true
					break
				}
			}
			Expect(foundConfigMapVolume).Should(BeTrue(), "Expected ConfigMap volume for %s", configMapName)

			// Check for context-init container that copies directory contents
			var foundContextInit bool
			for _, initC := range createdPod.Spec.InitContainers {
				if initC.Name == "context-init" {
					foundContextInit = true
					// Verify it has DIR_MAPPINGS environment variable
					for _, env := range initC.Env {
						if env.Name == "DIR_MAPPINGS" {
							Expect(env.Value).Should(ContainSubstring(mountPath))
							break
						}
					}
					break
				}
			}
			Expect(foundContextInit).Should(BeTrue(), "Expected context-init container for directory mount")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, configMap)).Should(Succeed())
		})
	})

	Context("Missing ConfigMap context", func() {
		It("Should fail when ConfigMap is not found", func() {
			jobName := "test-job-missing-configmap"
			description := "Test missing ConfigMap"

			By("Creating Job with ConfigMap context that doesn't exist")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeConfigMap,
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name: "non-existent-configmap",
								Key:  "key1",
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job transitions to Failed")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseFailed))

			By("Verifying error condition is set")
			var readyCondition *metav1.Condition
			for i := range createdJob.Status.Conditions {
				if createdJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeReady {
					readyCondition = &createdJob.Status.Conditions[i]
					break
				}
			}
			Expect(readyCondition).ShouldNot(BeNil())
			Expect(readyCondition.Message).Should(ContainSubstring("not found"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	// NOTE: URL Context type is defined in the API (ContextTypeURL) but not yet implemented
	// in the controller. This test is marked as Pending until the feature is implemented.
	Context("URL Context", func() {
		PIt("Should create url-fetch init container for URL context (TODO: implement URL context type)", func() {
			// This test verifies URL context type creates a url-fetch init container.
			// Currently returns "unknown context type: URL" error.
		})
	})

	Context("Git Context configuration", func() {
		It("Should create git-init container with correct arguments", func() {
			jobName := "test-job-git-context"
			description := "Test Git context"
			mountPath := "/workspace/source"

			By("Creating Job with Git context")
			depth := 1
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Name: "source-code",
							Type: kubeopenv1alpha1.ContextTypeGit,
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/example/repo.git",
								Ref:        "main",
								Depth:      &depth,
							},
							MountPath: mountPath,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job status")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking Pod has git-init-0 container")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Git init containers are named git-init-0, git-init-1, etc.
			var foundGitInit bool
			for _, initC := range createdPod.Spec.InitContainers {
				if initC.Name == "git-init-0" {
					foundGitInit = true
					// Verify git-init has correct environment variables
					var foundRepoUrl, foundRef bool
					for _, env := range initC.Env {
						if env.Name == "GIT_REPO" && env.Value == "https://github.com/example/repo.git" {
							foundRepoUrl = true
						}
						if env.Name == "GIT_REF" && env.Value == "main" {
							foundRef = true
						}
					}
					Expect(foundRepoUrl).Should(BeTrue(), "Expected GIT_REPO env var")
					Expect(foundRef).Should(BeTrue(), "Expected GIT_REF env var")
					break
				}
			}
			Expect(foundGitInit).Should(BeTrue(), "Expected git-init-0 container")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Server-mode Job execution", func() {
		It("Should create Pod that submits a job to the server URL", func() {
			agentName := "test-server-agent-job"
			jobName := "test-job-server-mode"
			description := "Test server mode job"

			By("Creating Server-mode Agent")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ExecutorImage:      "ghcr.io/cjblackout/kubeadp-devbox:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "test-agent",
					Port:               4096,
				},
			}
			createReadyAgent(ctx, agent)

			By("Waiting for Agent Deployment to be created")
			deploymentName := ServerDeploymentName(agentName)
			Eventually(func() error {
				var deployment appsv1.Deployment
				return k8sClient.Get(ctx, types.NamespacedName{
					Name:      deploymentName,
					Namespace: jobNamespace,
				}, &deployment)
			}, timeout, interval).Should(Succeed())

			By("Creating Job with Server-mode Agent")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job transitions to Running")
			jobLookupKey := types.NamespacedName{Name: jobName, Namespace: jobNamespace}
			createdJob := &kubeopenv1alpha1.Job{}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				if err := k8sClient.Get(ctx, jobLookupKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Checking Pod command runs job-submit against the server URL")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			container := createdPod.Spec.Containers[0]
			commandStr := fmt.Sprintf("%v", container.Command)
			Expect(commandStr).Should(ContainSubstring("job-submit"))
			Expect(commandStr).ShouldNot(ContainSubstring("--attach"))

			// Should contain server URL
			expectedURL := ServerURL(agentName, jobNamespace, 4096, "cluster.local")
			Expect(commandStr).Should(ContainSubstring(expectedURL))

			By("Checking the Pod mounts only the API token of the Agent kubeadp Secret")
			var tokenVolume *corev1.Volume
			for i := range createdPod.Spec.Volumes {
				if createdPod.Spec.Volumes[i].Name == KubeadpClientVolumeName {
					tokenVolume = &createdPod.Spec.Volumes[i]
				}
			}
			Expect(tokenVolume).ShouldNot(BeNil())
			Expect(tokenVolume.Secret.SecretName).Should(Equal(KubeadpSecretName(agentName)))
			Expect(tokenVolume.Secret.Items).Should(HaveLen(1))
			Expect(tokenVolume.Secret.Items[0].Key).Should(Equal(KubeadpAPITokenKey))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When Agent has CABundle configured", func() {
		It("Should mount CA bundle ConfigMap into all containers", func() {
			jobName := "test-job-cabundle-configmap"
			agentName := "test-agent-cabundle-cm"
			caConfigMapName := "test-ca-bundle-cm"
			caKey := "custom-ca.crt"
			description := "Test CA bundle from ConfigMap"

			By("Creating ConfigMap with test CA cert")
			caConfigMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      caConfigMapName,
					Namespace: jobNamespace,
				},
				Data: map[string]string{
					caKey: "-----BEGIN CERTIFICATE-----\nTEST_CA_CERT\n-----END CERTIFICATE-----",
				},
			}
			Expect(k8sClient.Create(ctx, caConfigMap)).Should(Succeed())

			By("Creating Agent with caBundle.configMapRef")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					CABundle: &kubeopenv1alpha1.CABundleConfig{
						ConfigMapRef: &kubeopenv1alpha1.CABundleReference{
							Name: caConfigMapName,
							Key:  caKey,
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with CABundle")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod has ca-bundle volume from ConfigMap")
			var foundCAVolume bool
			for _, vol := range createdPod.Spec.Volumes {
				if vol.Name == CABundleVolumeName {
					foundCAVolume = true
					Expect(vol.VolumeSource.ConfigMap).ShouldNot(BeNil(), "Expected ConfigMap volume source")
					Expect(vol.VolumeSource.ConfigMap.Name).Should(Equal(caConfigMapName))
					// Verify key projection to CABundleFileName
					Expect(vol.VolumeSource.ConfigMap.Items).Should(HaveLen(1))
					Expect(vol.VolumeSource.ConfigMap.Items[0].Key).Should(Equal(caKey))
					Expect(vol.VolumeSource.ConfigMap.Items[0].Path).Should(Equal(CABundleFileName))
					break
				}
			}
			Expect(foundCAVolume).Should(BeTrue(), "Expected ca-bundle volume")

			By("Verifying ALL init containers have CA bundle mount and env var")
			for _, initC := range createdPod.Spec.InitContainers {
				var hasCAMount bool
				for _, vm := range initC.VolumeMounts {
					if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath {
						hasCAMount = true
						break
					}
				}
				Expect(hasCAMount).Should(BeTrue(), fmt.Sprintf("Expected init container %q to have CA bundle mount", initC.Name))

				var hasCAEnv bool
				for _, env := range initC.Env {
					if env.Name == CustomCACertEnvVar && env.Value == CABundleMountPath+"/"+CABundleFileName {
						hasCAEnv = true
						break
					}
				}
				Expect(hasCAEnv).Should(BeTrue(), fmt.Sprintf("Expected init container %q to have %s env var", initC.Name, CustomCACertEnvVar))
			}

			By("Verifying worker container has CA bundle mount and env var")
			workerContainer := createdPod.Spec.Containers[0]
			var hasWorkerCAMount bool
			for _, vm := range workerContainer.VolumeMounts {
				if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath {
					hasWorkerCAMount = true
					break
				}
			}
			Expect(hasWorkerCAMount).Should(BeTrue(), "Expected worker container to have CA bundle mount")

			var hasWorkerCAEnv bool
			for _, env := range workerContainer.Env {
				if env.Name == CustomCACertEnvVar && env.Value == CABundleMountPath+"/"+CABundleFileName {
					hasWorkerCAEnv = true
					break
				}
			}
			Expect(hasWorkerCAEnv).Should(BeTrue(), fmt.Sprintf("Expected worker container to have %s env var", CustomCACertEnvVar))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, caConfigMap)).Should(Succeed())
		})

		It("Should mount CA bundle Secret into all containers", func() {
			jobName := "test-job-cabundle-secret"
			agentName := "test-agent-cabundle-secret"
			caSecretName := "test-ca-bundle-secret"
			caKey := "custom-ca.pem"
			description := "Test CA bundle from Secret"

			By("Creating Secret with test CA cert")
			caSecret := &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{
					Name:      caSecretName,
					Namespace: jobNamespace,
				},
				Data: map[string][]byte{
					caKey: []byte("-----BEGIN CERTIFICATE-----\nTEST_CA_CERT_SECRET\n-----END CERTIFICATE-----"),
				},
			}
			Expect(k8sClient.Create(ctx, caSecret)).Should(Succeed())

			By("Creating Agent with caBundle.secretRef")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					CABundle: &kubeopenv1alpha1.CABundleConfig{
						SecretRef: &kubeopenv1alpha1.CABundleReference{
							Name: caSecretName,
							Key:  caKey,
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with CABundle Secret")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod has ca-bundle volume from Secret")
			var foundCAVolume bool
			for _, vol := range createdPod.Spec.Volumes {
				if vol.Name == CABundleVolumeName {
					foundCAVolume = true
					Expect(vol.VolumeSource.Secret).ShouldNot(BeNil(), "Expected Secret volume source")
					Expect(vol.VolumeSource.Secret.SecretName).Should(Equal(caSecretName))
					// Verify key projection to CABundleFileName
					Expect(vol.VolumeSource.Secret.Items).Should(HaveLen(1))
					Expect(vol.VolumeSource.Secret.Items[0].Key).Should(Equal(caKey))
					Expect(vol.VolumeSource.Secret.Items[0].Path).Should(Equal(CABundleFileName))
					break
				}
			}
			Expect(foundCAVolume).Should(BeTrue(), "Expected ca-bundle volume from Secret")

			By("Verifying ALL init containers have CA bundle mount and env var")
			for _, initC := range createdPod.Spec.InitContainers {
				var hasCAMount bool
				for _, vm := range initC.VolumeMounts {
					if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath {
						hasCAMount = true
						break
					}
				}
				Expect(hasCAMount).Should(BeTrue(), fmt.Sprintf("Expected init container %q to have CA bundle mount", initC.Name))

				var hasCAEnv bool
				for _, env := range initC.Env {
					if env.Name == CustomCACertEnvVar {
						hasCAEnv = true
						break
					}
				}
				Expect(hasCAEnv).Should(BeTrue(), fmt.Sprintf("Expected init container %q to have %s env var", initC.Name, CustomCACertEnvVar))
			}

			By("Verifying worker container has CA bundle mount and env var")
			workerContainer := createdPod.Spec.Containers[0]
			var hasWorkerCAMount bool
			for _, vm := range workerContainer.VolumeMounts {
				if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath {
					hasWorkerCAMount = true
					break
				}
			}
			Expect(hasWorkerCAMount).Should(BeTrue(), "Expected worker container to have CA bundle mount")

			var hasWorkerCAEnv bool
			for _, env := range workerContainer.Env {
				if env.Name == CustomCACertEnvVar {
					hasWorkerCAEnv = true
					break
				}
			}
			Expect(hasWorkerCAEnv).Should(BeTrue(), fmt.Sprintf("Expected worker container to have %s env var", CustomCACertEnvVar))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, caSecret)).Should(Succeed())
		})

		It("Should mount CA bundle in git-init containers when Git context is used", func() {
			jobName := "test-job-cabundle-git"
			agentName := "test-agent-cabundle-git"
			caConfigMapName := "test-ca-bundle-git-cm"
			description := "Test CA bundle with Git context"
			mountPath := "/workspace/source"

			By("Creating ConfigMap with test CA cert")
			caConfigMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      caConfigMapName,
					Namespace: jobNamespace,
				},
				Data: map[string]string{
					"ca-bundle.crt": "-----BEGIN CERTIFICATE-----\nTEST_CA_FOR_GIT\n-----END CERTIFICATE-----",
				},
			}
			Expect(k8sClient.Create(ctx, caConfigMap)).Should(Succeed())

			By("Creating Agent with caBundle and Git context")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					CABundle: &kubeopenv1alpha1.CABundleConfig{
						ConfigMapRef: &kubeopenv1alpha1.CABundleReference{
							Name: caConfigMapName,
							// No key specified - should use default
						},
					},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Name: "source-repo",
							Type: kubeopenv1alpha1.ContextTypeGit,
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/example/repo.git",
								Ref:        "main",
							},
							MountPath: mountPath,
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with CABundle + Git context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying git-init-0 init container has CA bundle mount and env var")
			var foundGitInit bool
			for _, initC := range createdPod.Spec.InitContainers {
				if initC.Name == "git-init-0" {
					foundGitInit = true

					// Check CA bundle volume mount
					var hasCAMount bool
					for _, vm := range initC.VolumeMounts {
						if vm.Name == CABundleVolumeName && vm.MountPath == CABundleMountPath {
							hasCAMount = true
							break
						}
					}
					Expect(hasCAMount).Should(BeTrue(), "Expected git-init-0 to have CA bundle mount")

					// Check CUSTOM_CA_CERT_PATH env var
					var hasCAEnv bool
					for _, env := range initC.Env {
						if env.Name == CustomCACertEnvVar && env.Value == CABundleMountPath+"/"+CABundleFileName {
							hasCAEnv = true
							break
						}
					}
					Expect(hasCAEnv).Should(BeTrue(), fmt.Sprintf("Expected git-init-0 to have %s env var", CustomCACertEnvVar))
					break
				}
			}
			Expect(foundGitInit).Should(BeTrue(), "Expected git-init-0 container")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, caConfigMap)).Should(Succeed())
		})

		It("Should use default key for ConfigMap when not specified", func() {
			jobName := "test-job-cabundle-default-key"
			agentName := "test-agent-cabundle-defkey"
			caConfigMapName := "test-ca-bundle-defkey-cm"
			description := "Test CA bundle default key"

			By("Creating ConfigMap with default key")
			caConfigMap := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      caConfigMapName,
					Namespace: jobNamespace,
				},
				Data: map[string]string{
					DefaultCABundleConfigMapKey: "-----BEGIN CERTIFICATE-----\nTEST_CA_DEFAULT_KEY\n-----END CERTIFICATE-----",
				},
			}
			Expect(k8sClient.Create(ctx, caConfigMap)).Should(Succeed())

			By("Creating Agent with caBundle.configMapRef without key")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					CABundle: &kubeopenv1alpha1.CABundleConfig{
						ConfigMapRef: &kubeopenv1alpha1.CABundleReference{
							Name: caConfigMapName,
							// Key intentionally omitted - should default to DefaultCABundleConfigMapKey
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying volume uses default key ca-bundle.crt")
			var foundCAVolume bool
			for _, vol := range createdPod.Spec.Volumes {
				if vol.Name == CABundleVolumeName {
					foundCAVolume = true
					Expect(vol.VolumeSource.ConfigMap).ShouldNot(BeNil())
					Expect(vol.VolumeSource.ConfigMap.Items).Should(HaveLen(1))
					Expect(vol.VolumeSource.ConfigMap.Items[0].Key).Should(Equal(DefaultCABundleConfigMapKey),
						"Expected default key %q when no key is specified", DefaultCABundleConfigMapKey)
					Expect(vol.VolumeSource.ConfigMap.Items[0].Path).Should(Equal(CABundleFileName))
					break
				}
			}
			Expect(foundCAVolume).Should(BeTrue(), "Expected ca-bundle volume")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, caConfigMap)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent proxy configuration", func() {
		It("Should inject proxy environment variables into all containers", func() {
			jobName := "test-job-proxy"
			agentName := "agent-proxy-test"
			description := "Test proxy configuration"

			By("Creating Agent with proxy config")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					Proxy: &kubeopenv1alpha1.ProxyConfig{
						HttpProxy:  "http://proxy.corp:8080",
						HttpsProxy: "http://proxy.corp:8080",
						NoProxy:    "localhost,10.0.0.0/8",
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with proxy")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Helper to check proxy env vars on a container
			checkProxyEnvVars := func(envList []corev1.EnvVar, containerName string) {
				envMap := make(map[string]string)
				for _, e := range envList {
					envMap[e.Name] = e.Value
				}
				Expect(envMap).Should(HaveKeyWithValue("HTTP_PROXY", "http://proxy.corp:8080"),
					"Expected %s to have HTTP_PROXY", containerName)
				Expect(envMap).Should(HaveKeyWithValue("http_proxy", "http://proxy.corp:8080"),
					"Expected %s to have http_proxy", containerName)
				Expect(envMap).Should(HaveKeyWithValue("HTTPS_PROXY", "http://proxy.corp:8080"),
					"Expected %s to have HTTPS_PROXY", containerName)
				Expect(envMap).Should(HaveKeyWithValue("https_proxy", "http://proxy.corp:8080"),
					"Expected %s to have https_proxy", containerName)
				Expect(envMap).Should(HaveKey("NO_PROXY"),
					"Expected %s to have NO_PROXY", containerName)
				Expect(envMap["NO_PROXY"]).Should(ContainSubstring(".svc"),
					"Expected %s NO_PROXY to contain .svc", containerName)
				Expect(envMap["NO_PROXY"]).Should(ContainSubstring(".cluster.local"),
					"Expected %s NO_PROXY to contain .cluster.local", containerName)
				Expect(envMap).Should(HaveKey("no_proxy"),
					"Expected %s to have no_proxy", containerName)
				Expect(envMap["no_proxy"]).Should(ContainSubstring(".svc"),
					"Expected %s no_proxy to contain .svc", containerName)
				Expect(envMap["no_proxy"]).Should(ContainSubstring(".cluster.local"),
					"Expected %s no_proxy to contain .cluster.local", containerName)
			}

			By("Verifying ALL init containers have proxy env vars")
			for _, initC := range createdPod.Spec.InitContainers {
				checkProxyEnvVars(initC.Env, fmt.Sprintf("init container %q", initC.Name))
			}

			By("Verifying worker container has proxy env vars")
			Expect(createdPod.Spec.Containers).Should(HaveLen(1))
			checkProxyEnvVars(createdPod.Spec.Containers[0].Env, "worker container")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent imagePullSecrets", func() {
		It("Should add imagePullSecrets to the Pod spec", func() {
			jobName := "test-job-pullsecrets"
			agentName := "agent-pullsecrets-test"
			description := "Test imagePullSecrets"

			By("Creating Agent with imagePullSecrets")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					ImagePullSecrets: []corev1.LocalObjectReference{
						{Name: "harbor-secret"},
						{Name: "gcr-secret"},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with imagePullSecrets")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod has imagePullSecrets")
			Expect(createdPod.Spec.ImagePullSecrets).Should(HaveLen(2))
			secretNames := make([]string, len(createdPod.Spec.ImagePullSecrets))
			for i, s := range createdPod.Spec.ImagePullSecrets {
				secretNames[i] = s.Name
			}
			Expect(secretNames).Should(ContainElement("harbor-secret"))
			Expect(secretNames).Should(ContainElement("gcr-secret"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When creating a Job, Pod has default security context", func() {
		It("Should apply restricted default security context to all containers", func() {
			jobName := "test-job-default-secctx"
			description := "Test default security context"

			By("Creating Job referencing shared test agent")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			// Helper to verify default security context on a container
			verifyDefaultSecCtx := func(sc *corev1.SecurityContext, containerName string) {
				Expect(sc).ShouldNot(BeNil(), "Expected %s to have security context", containerName)
				Expect(sc.AllowPrivilegeEscalation).ShouldNot(BeNil(),
					"Expected %s to have AllowPrivilegeEscalation set", containerName)
				Expect(*sc.AllowPrivilegeEscalation).Should(BeFalse(),
					"Expected %s AllowPrivilegeEscalation=false", containerName)
				Expect(sc.Capabilities).ShouldNot(BeNil(),
					"Expected %s to have Capabilities set", containerName)
				Expect(sc.Capabilities.Drop).Should(ContainElement(corev1.Capability("ALL")),
					"Expected %s to drop ALL capabilities", containerName)
				Expect(sc.SeccompProfile).ShouldNot(BeNil(),
					"Expected %s to have SeccompProfile set", containerName)
				Expect(sc.SeccompProfile.Type).Should(Equal(corev1.SeccompProfileTypeRuntimeDefault),
					"Expected %s SeccompProfile=RuntimeDefault", containerName)
			}

			By("Verifying worker container has default security context")
			Expect(createdPod.Spec.Containers).Should(HaveLen(1))
			verifyDefaultSecCtx(createdPod.Spec.Containers[0].SecurityContext, "worker container")

			By("Verifying init containers have default security context")
			for _, initC := range createdPod.Spec.InitContainers {
				verifyDefaultSecCtx(initC.SecurityContext, fmt.Sprintf("init container %q", initC.Name))
			}

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("When creating a Job with Agent custom security context", func() {
		It("Should apply custom security context to the Pod and containers", func() {
			jobName := "test-job-custom-secctx"
			agentName := "agent-custom-secctx-test"
			description := "Test custom security context"

			By("Creating Agent with custom security contexts")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "default",
					WorkspaceDir:       "/workspace",
					PodSpec: &kubeopenv1alpha1.AgentPodSpec{
						SecurityContext: &corev1.SecurityContext{
							RunAsNonRoot:             boolPtr(true),
							AllowPrivilegeEscalation: boolPtr(false),
						},
						PodSecurityContext: &corev1.PodSecurityContext{
							RunAsUser: ptr.To[int64](1000),
							FSGroup:   ptr.To[int64](1000),
						},
					},
				},
			}
			createReadyAgent(ctx, agent)

			By("Creating Job referencing Agent with custom security context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Pod to be created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podLookupKey := types.NamespacedName{Name: podName, Namespace: jobNamespace}
			createdPod := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podLookupKey, createdPod) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying worker container has custom security context")
			workerSC := createdPod.Spec.Containers[0].SecurityContext
			Expect(workerSC).ShouldNot(BeNil())
			Expect(workerSC.RunAsNonRoot).ShouldNot(BeNil())
			Expect(*workerSC.RunAsNonRoot).Should(BeTrue())
			Expect(workerSC.AllowPrivilegeEscalation).ShouldNot(BeNil())
			Expect(*workerSC.AllowPrivilegeEscalation).Should(BeFalse())

			By("Verifying Pod has custom pod-level security context")
			podSC := createdPod.Spec.SecurityContext
			Expect(podSC).ShouldNot(BeNil())
			Expect(podSC.RunAsUser).ShouldNot(BeNil())
			Expect(*podSC.RunAsUser).Should(Equal(int64(1000)))
			Expect(podSC.FSGroup).ShouldNot(BeNil())
			Expect(*podSC.FSGroup).Should(Equal(int64(1000)))

			By("Verifying init containers still have default security context")
			for _, initC := range createdPod.Spec.InitContainers {
				Expect(initC.SecurityContext).ShouldNot(BeNil(),
					"Expected init container %q to have security context", initC.Name)
				Expect(initC.SecurityContext.AllowPrivilegeEscalation).ShouldNot(BeNil(),
					"Expected init container %q to have AllowPrivilegeEscalation set", initC.Name)
				Expect(*initC.SecurityContext.AllowPrivilegeEscalation).Should(BeFalse(),
					"Expected init container %q AllowPrivilegeEscalation=false", initC.Name)
			}

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("When Agent server is not ready", func() {
		It("Should queue Job when agent server is not ready and run when it becomes ready", func() {
			agentName := "test-agent-server-not-ready"
			description := "# Test server readiness"

			By("Creating Agent without marking it ready")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent-sa",
					WorkspaceDir:       "/workspace",
				},
			}
			Expect(k8sClient.Create(ctx, agent)).Should(Succeed())

			By("Creating a Job targeting the not-ready Agent")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-server-not-ready",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job is Queued due to server not ready")
			jobKey := types.NamespacedName{Name: job.Name, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Verifying Queued condition has AgentServerNotReady reason")
			updatedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, updatedJob)).Should(Succeed())
			var queuedCondition *metav1.Condition
			for i := range updatedJob.Status.Conditions {
				if updatedJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeQueued {
					queuedCondition = &updatedJob.Status.Conditions[i]
					break
				}
			}
			Expect(queuedCondition).ShouldNot(BeNil())
			Expect(queuedCondition.Status).Should(Equal(metav1.ConditionTrue))
			Expect(queuedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonAgentServerNotReady))

			By("Simulating Deployment becoming ready")
			deployName := ServerDeploymentName(agentName)
			deployKey := types.NamespacedName{Name: deployName, Namespace: jobNamespace}
			Eventually(func() error {
				deploy := &appsv1.Deployment{}
				if err := k8sClient.Get(ctx, deployKey, deploy); err != nil {
					return err
				}
				deploy.Status.ObservedGeneration = deploy.Generation
				deploy.Status.UpdatedReplicas = 1
				deploy.Status.Replicas = 1
				deploy.Status.ReadyReplicas = 1
				deploy.Status.AvailableReplicas = 1
				return k8sClient.Status().Update(ctx, deploy)
			}, timeout, interval).Should(Succeed())

			By("Waiting for Agent to become ready")
			agentKey := types.NamespacedName{Name: agentName, Namespace: jobNamespace}
			Eventually(func() bool {
				a := &kubeopenv1alpha1.Agent{}
				if err := k8sClient.Get(ctx, agentKey, a); err != nil {
					return false
				}
				return a.Status.Ready
			}, timeout, interval).Should(BeTrue())

			By("Checking Job transitions to Running")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})

		It("Should queue Job when agent server is not ready even with capacity available", func() {
			agentName := "test-agent-notready-with-capacity"
			description := "# Test server readiness with capacity"
			maxConcurrent := int32(5)

			By("Creating Agent with capacity but not ready")
			agent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      agentName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					ServiceAccountName: "test-agent-sa",
					WorkspaceDir:       "/workspace",
					MaxConcurrentJobs:  &maxConcurrent,
				},
			}
			// Intentionally NOT using createReadyAgent — agent should remain not-ready
			Expect(k8sClient.Create(ctx, agent)).Should(Succeed())

			By("Creating a Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      "test-job-notready-capacity",
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Checking Job is Queued (server readiness checked before capacity)")
			jobKey := types.NamespacedName{Name: job.Name, Namespace: jobNamespace}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				updatedJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, updatedJob); err != nil {
					return ""
				}
				return updatedJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseQueued))

			By("Verifying reason is AgentServerNotReady, not AgentAtCapacity")
			updatedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, updatedJob)).Should(Succeed())
			var queuedCondition *metav1.Condition
			for i := range updatedJob.Status.Conditions {
				if updatedJob.Status.Conditions[i].Type == kubeopenv1alpha1.ConditionTypeQueued {
					queuedCondition = &updatedJob.Status.Conditions[i]
					break
				}
			}
			Expect(queuedCondition).ShouldNot(BeNil())
			Expect(queuedCondition.Reason).Should(Equal(kubeopenv1alpha1.ReasonAgentServerNotReady))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, agent)).Should(Succeed())
		})
	})

	Context("Job with AgentTemplate that has plugins", func() {
		It("Should create Pod with plugin-init container", func() {
			templateName := "test-plugin-template"
			jobName := "test-job-plugin"

			By("Creating an AgentTemplate with plugins")
			tmpl := &kubeopenv1alpha1.AgentTemplate{
				ObjectMeta: metav1.ObjectMeta{
					Name:      templateName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.AgentTemplateSpec{
					ExecutorImage:      "test-executor:latest",
					WorkspaceDir:       "/workspace",
					ServiceAccountName: "default",
					Plugins: []kubeopenv1alpha1.PluginSpec{
						{Name: "@kubeopencode/test-plugin", Target: "server"},
					},
				},
			}
			Expect(k8sClient.Create(ctx, tmpl)).Should(Succeed())

			By("Creating a Job referencing this AgentTemplate (ephemeral mode)")
			desc := "Test plugins in job pod"
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: jobNamespace,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					TemplateRef: &kubeopenv1alpha1.AgentTemplateReference{Name: templateName},
					Description: &desc,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Expecting a Pod to be created with plugin-init init container")
			Eventually(func() bool {
				podList := &corev1.PodList{}
				if err := k8sClient.List(ctx, podList,
					client.InNamespace(jobNamespace),
					client.MatchingLabels{"kubeopencode.io/job": jobName},
				); err != nil || len(podList.Items) == 0 {
					return false
				}
				pod := &podList.Items[0]
				for _, c := range pod.Spec.InitContainers {
					if c.Name == "plugin-init" {
						return true
					}
				}
				return false
			}, timeout, interval).Should(BeTrue(), "expected plugin-init init container in Job Pod")

			By("Verifying Pod has plugins volume")
			podList := &corev1.PodList{}
			Expect(k8sClient.List(ctx, podList,
				client.InNamespace(jobNamespace),
				client.MatchingLabels{"kubeopencode.io/job": jobName},
			)).Should(Succeed())
			Expect(podList.Items).Should(HaveLen(1))

			pod := &podList.Items[0]
			hasPluginsVolume := false
			for _, v := range pod.Spec.Volumes {
				if v.Name == PluginsVolumeName {
					hasPluginsVolume = true
				}
			}
			Expect(hasPluginsVolume).Should(BeTrue(), "expected plugins volume in Job Pod")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, tmpl)).Should(Succeed())
		})
	})
})
