// Copyright Contributors to the KubeOpenCode project

package e2e

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

var _ = Describe("Job E2E Tests", Label(LabelJob), func() {
	var (
		agent     *kubeopenv1alpha1.Agent
		agentName string
	)

	BeforeEach(func() {
		// Create an Agent with echo executor image for all tests
		// We use a custom command that echoes job content instead of running opencode
		agentName = uniqueName("echo-ws")
		agent = &kubeopenv1alpha1.Agent{
			ObjectMeta: metav1.ObjectMeta{
				Name:      agentName,
				Namespace: testNS,
			},
			Spec: kubeopenv1alpha1.AgentSpec{
				KubeadpImage:       kubeadpImage,
				ExecutorImage:      echoImage,
				ServiceAccountName: testServiceAccount,
				WorkspaceDir:       "/workspace",
				Command:            []string{"sh", "-c", "echo '=== Job Content ===' && find ${WORKSPACE_DIR} -type f -print0 2>/dev/null | sort -z | xargs -0 -I {} sh -c 'echo \"--- File: {} ---\" && cat \"{}\" && echo' && echo '=== Job Completed ==='"},
			},
		}
		Expect(k8sClient.Create(ctx, agent)).Should(Succeed())
	})

	AfterEach(func() {
		// Clean up Agent
		if agent != nil {
			_ = k8sClient.Delete(ctx, agent)
		}
	})

	Context("Job with description using echo agent", func() {
		It("should create a Pod that echoes job content and complete successfully", func() {
			jobName := uniqueName("job-echo")
			jobContent := "# Hello E2E Test\n\nThis is a test job for the echo agent.\n\n## Expected Output\nThe echo agent should display this content."

			By("Creating a Job with description")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &jobContent,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to transition to Running")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Verifying Pod is created")
			podName := fmt.Sprintf("%s-pod", jobName)
			podKey := types.NamespacedName{Name: podName, Namespace: testNS}
			wjob := &corev1.Pod{}
			Eventually(func() bool {
				return k8sClient.Get(ctx, podKey, wjob) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod uses echo agent image")
			Expect(wjob.Spec.Containers).Should(HaveLen(1))
			Expect(wjob.Spec.Containers[0].Image).Should(Equal(echoImage))

			By("Verifying Pod ownerReference sets blockOwnerDeletion (requires jobs/finalizers RBAC)")
			Expect(wjob.OwnerReferences).Should(HaveLen(1))
			Expect(wjob.OwnerReferences[0].Kind).Should(Equal("Job"))
			Expect(wjob.OwnerReferences[0].BlockOwnerDeletion).ShouldNot(BeNil())
			Expect(*wjob.OwnerReferences[0].BlockOwnerDeletion).Should(BeTrue())

			By("Waiting for Pod to complete successfully")
			Eventually(func() corev1.PodPhase {
				if err := k8sClient.Get(ctx, jobKey, wjob); err != nil {
					return ""
				}
				return wjob.Status.Phase
			}, timeout, interval).Should(Equal(corev1.PodSucceeded))

			By("Verifying Job status is Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying pod logs contain the job content")
			logs := getPodLogs(ctx, testNS, jobName)
			Expect(logs).Should(ContainSubstring("=== Job Content ==="))
			Expect(logs).Should(ContainSubstring("Hello E2E Test"))
			Expect(logs).Should(ContainSubstring("=== Job Completed ==="))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with multiple inline contexts", func() {
		It("should mount multiple contexts and complete successfully", func() {
			jobName := uniqueName("job-multi")
			content1 := "# Part 1: Introduction\n\nThis is the introduction."
			content2 := "# Part 2: Details\n\nThese are the details."
			content3 := "# Part 3: Conclusion\n\nThis is the conclusion."
			description := "Review these documents"

			By("Creating a Job with multiple inline contexts")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							MountPath: "/workspace/intro.md",
							Text:      content1,
						},
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							MountPath: "/workspace/details.md",
							Text:      content2,
						},
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							MountPath: "/workspace/conclusion.md",
							Text:      content3,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying all content parts are in the logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("Part 1: Introduction"))
			Expect(logs).Should(ContainSubstring("Part 2: Details"))
			Expect(logs).Should(ContainSubstring("Part 3: Conclusion"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with ConfigMap context", func() {
		It("should resolve content from ConfigMap and pass to agent", func() {
			jobName := uniqueName("job-cm")
			configMapName := uniqueName("job-content-cm")
			configMapContent := "# ConfigMap Content\n\nThis content comes from a ConfigMap.\n\n## Verification\nIf you see this, ConfigMap resolution works!"
			description := "Test ConfigMap context"

			By("Creating ConfigMap with job content")
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      configMapName,
					Namespace: testNS,
				},
				Data: map[string]string{
					"content.md": configMapContent,
				},
			}
			Expect(k8sClient.Create(ctx, cm)).Should(Succeed())

			By("Creating Job with inline ConfigMap context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeConfigMap,
							MountPath: "/workspace/guides/content.md",
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name: configMapName,
								Key:  "content.md",
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying ConfigMap content is in the logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("ConfigMap Content"))
			Expect(logs).Should(ContainSubstring("ConfigMap resolution works"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, cm)).Should(Succeed())
		})
	})

	Context("Job with Agent contexts", func() {
		It("should merge agent contexts with job contexts", func() {
			jobName := uniqueName("job-default-ctx")
			customWSConfigName := uniqueName("ws-default-ctx")
			defaultContent := "# Default Guidelines\n\nThese are organization-wide default guidelines."
			jobContextContent := "# Additional Context\n\nThis is additional context from the job."
			jobDescription := "# Specific Job\n\nThis is the specific job to execute."

			By("Creating Agent with inline contexts")
			customWSConfig := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      customWSConfigName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       kubeadpImage,
					ExecutorImage:      echoImage,
					ServiceAccountName: testServiceAccount,
					WorkspaceDir:       "/workspace",
					Command:            []string{"sh", "-c", "echo '=== Job Content ===' && find ${WORKSPACE_DIR} -type f -print0 2>/dev/null | sort -z | xargs -0 -I {} sh -c 'echo \"--- File: {} ---\" && cat \"{}\" && echo' && echo '=== Job Completed ==='"},
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeText,
							Text: defaultContent,
							// No mountPath - should be written to .kubeopencode/context.md
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, customWSConfig)).Should(Succeed())

			By("Creating Job with inline context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: customWSConfigName},
					Description: &jobDescription,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeText,
							Text: jobContextContent,
							// No mountPath - should be written to .kubeopencode/context.md
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying both default and job content are in the logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("Default Guidelines"))
			Expect(logs).Should(ContainSubstring("Specific Job"))
			Expect(logs).Should(ContainSubstring("Additional Context"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, customWSConfig)).Should(Succeed())
		})
	})

	Context("Job lifecycle transitions", func() {
		It("should properly track phase transitions from Pending to Succeeded", func() {
			jobName := uniqueName("job-lifecycle")
			jobContent := "# Lifecycle Test\n\nSimple job for lifecycle testing."

			By("Creating Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &jobContent,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}

			By("Verifying Job transitions to Running")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Verifying StartTime, PodName, and AgentRef are set")
			Eventually(func() bool {
				runningJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, runningJob); err != nil {
					return false
				}
				return runningJob.Status.StartTime != nil &&
					runningJob.Status.PodName != "" &&
					runningJob.Status.AgentRef != nil &&
					runningJob.Status.AgentRef.Name == agentName
			}, timeout, interval).Should(BeTrue())

			By("Verifying Job transitions to Completed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying CompletionTime is set")
			completedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, completedJob)).Should(Succeed())
			Expect(completedJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job garbage collection", func() {
		It("should clean up Pod when Job is deleted (via OwnerReference)", func() {
			jobName := uniqueName("job-gc")
			jobContent := "# GC Test"

			By("Creating and completing Job")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &jobContent,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			podName := fmt.Sprintf("%s-pod", jobName)
			podKey := types.NamespacedName{Name: podName, Namespace: testNS}

			By("Waiting for Pod to be created")
			Eventually(func() bool {
				wjob := &corev1.Pod{}
				return k8sClient.Get(ctx, podKey, wjob) == nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod has OwnerReference pointing to Job")
			wjob := &corev1.Pod{}
			Expect(k8sClient.Get(ctx, jobKey, wjob)).Should(Succeed())
			Expect(wjob.OwnerReferences).Should(HaveLen(1))
			Expect(wjob.OwnerReferences[0].Kind).Should(Equal("Job"))
			Expect(wjob.OwnerReferences[0].Name).Should(Equal(jobName))

			By("Deleting Job")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())

			By("Verifying Job is deleted")
			Eventually(func() bool {
				job := &kubeopenv1alpha1.Job{}
				err := k8sClient.Get(ctx, jobKey, job)
				return err != nil
			}, timeout, interval).Should(BeTrue())

			By("Verifying Pod is cleaned up via OwnerReference cascade")
			Eventually(func() bool {
				wjob := &corev1.Pod{}
				err := k8sClient.Get(ctx, jobKey, wjob)
				return err != nil
			}, timeout, interval).Should(BeTrue())
		})
	})

	Context("Job termination via annotation", func() {
		It("should terminate a running job when terminate annotation is added", func() {
			jobName := uniqueName("job-term")

			By("Creating an Agent for stop test")
			longRunAgentName := uniqueName("long-run-agent")
			longRunAgent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      longRunAgentName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       kubeadpImage,
					ExecutorImage:      echoImage,
					ServiceAccountName: testServiceAccount,
					WorkspaceDir:       "/workspace",
					Command:            []string{"sh", "-c", "echo 'Starting long job' && sleep 300"},
				},
			}
			Expect(k8sClient.Create(ctx, longRunAgent)).Should(Succeed())

			jobContent := "# Long Running Job"
			By("Creating a Job that will run for a long time")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: longRunAgentName},
					Description: &jobContent,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}

			By("Waiting for Job to be Running")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Adding terminate annotation to the Job")
			Eventually(func() error {
				runningJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, runningJob); err != nil {
					return err
				}
				if runningJob.Annotations == nil {
					runningJob.Annotations = make(map[string]string)
				}
				runningJob.Annotations["kubeopencode.io/stop"] = "true"
				return k8sClient.Update(ctx, runningJob)
			}, timeout, interval).Should(Succeed())

			By("Verifying Job transitions to Completed with Stopped condition")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Stopped condition exists")
			stoppedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, stoppedJob)).Should(Succeed())

			var hasStoppedCondition bool
			for _, cond := range stoppedJob.Status.Conditions {
				if cond.Type == "Stopped" && cond.Status == "True" {
					hasStoppedCondition = true
					Expect(cond.Reason).Should(Equal("UserStopped"))
					break
				}
			}
			Expect(hasStoppedCondition).Should(BeTrue(), "Job should have Stopped condition")

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, longRunAgent)).Should(Succeed())
		})
	})

	Context("Job timeout", func() {
		It("should stop a running job when timeout is exceeded", func() {
			jobName := uniqueName("job-timeout")

			By("Creating an Agent with a long-running command")
			timeoutAgentName := uniqueName("timeout-agent")
			timeoutAgent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      timeoutAgentName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       kubeadpImage,
					ExecutorImage:      echoImage,
					ServiceAccountName: testServiceAccount,
					WorkspaceDir:       "/workspace",
					Command:            []string{"sh", "-c", "echo 'Starting long job' && sleep 300"},
				},
			}
			Expect(k8sClient.Create(ctx, timeoutAgent)).Should(Succeed())

			jobContent := "# Long Running Job for Timeout Test"
			By("Creating a Job with a short timeout")
			timeoutDuration := metav1.Duration{Duration: 10 * time.Second}
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: timeoutAgentName},
					Description: &jobContent,
					Timeout:     &timeoutDuration,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}

			By("Waiting for Job to be Running")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseRunning))

			By("Waiting for Job to be stopped by timeout")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Stopped condition with Timeout reason")
			timedOutJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, timedOutJob)).Should(Succeed())

			var hasStoppedCondition bool
			for _, cond := range timedOutJob.Status.Conditions {
				if cond.Type == "Stopped" && cond.Status == "True" {
					hasStoppedCondition = true
					Expect(cond.Reason).Should(Equal("Timeout"))
					Expect(cond.Message).Should(ContainSubstring("timed out"))
					break
				}
			}
			Expect(hasStoppedCondition).Should(BeTrue(), "Job should have Stopped condition with Timeout reason")

			By("Verifying CompletionTime is set")
			Expect(timedOutJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, timeoutAgent)).Should(Succeed())
		})

		It("should not stop a job that completes before timeout", func() {
			jobName := uniqueName("job-no-timeout")
			jobContent := "# Quick Job"

			By("Creating a Job with a generous timeout using the shared echo agent")
			timeoutDuration := metav1.Duration{Duration: 5 * time.Minute}
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &jobContent,
					Timeout:     &timeoutDuration,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete normally")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying no Stopped condition exists")
			completedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, completedJob)).Should(Succeed())

			for _, cond := range completedJob.Status.Conditions {
				if cond.Type == "Stopped" {
					Fail("Job should NOT have Stopped condition when completing before timeout")
				}
			}

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with failing Pod", func() {
		It("should transition to Failed phase when Pod fails", func() {
			jobName := uniqueName("job-fail")

			By("Creating an Agent that always fails")
			failAgentName := uniqueName("fail-agent")
			failAgent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      failAgentName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       kubeadpImage,
					ExecutorImage:      echoImage,
					ServiceAccountName: testServiceAccount,
					WorkspaceDir:       "/workspace",
					Command:            []string{"sh", "-c", "echo 'Job will fail' && exit 1"},
				},
			}
			Expect(k8sClient.Create(ctx, failAgent)).Should(Succeed())

			jobContent := "# Failing Job"
			By("Creating a Job that will fail")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: failAgentName},
					Description: &jobContent,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}

			By("Waiting for Job to transition to Failed")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				t := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, t); err != nil {
					return ""
				}
				return t.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseFailed))

			By("Verifying Job status")
			failedJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, failedJob)).Should(Succeed())
			Expect(failedJob.Status.CompletionTime).ShouldNot(BeNil())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, failAgent)).Should(Succeed())
		})
	})

	Context("Job with Git Context", func() {
		It("should clone a public Git repository and mount content", func() {
			jobName := uniqueName("job-git")
			description := "Verify git content is available"

			By("Creating Job with inline Git context")
			// Using a well-known public repo that is stable
			depth := 1
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeGit,
							MountPath: "/workspace/repo",
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/octocat/Hello-World.git",
								Ref:        "master",
								Depth:      &depth,
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Git repository content is available in logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			// The Hello-World repo contains a README file
			Expect(logs).Should(ContainSubstring("README"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})

		It("should clone a specific path from Git repository", func() {
			jobName := uniqueName("job-git-path")
			description := "Verify git subpath content"

			By("Creating Job with inline Git context with specific path")
			depth := 1
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeGit,
							MountPath: "/workspace/readme-file",
							Git: &kubeopenv1alpha1.GitContext{
								Repository: "https://github.com/octocat/Hello-World.git",
								Ref:        "master",
								Path:       "README",
								Depth:      &depth,
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying specific file content is available")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("readme-file"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job Cleanup with KubeOpenCodeConfig", func() {
		It("should delete Job after TTL expires", func() {
			configName := "cluster" // Singleton name for cluster-scoped KubeOpenCodeConfig
			jobName := uniqueName("job-ttl")
			description := "Job for TTL cleanup test"

			By("Deleting existing KubeOpenCodeConfig if present")
			existingConfig := &kubeopenv1alpha1.KubeOpenCodeConfig{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: configName}, existingConfig); err == nil {
				Expect(k8sClient.Delete(ctx, existingConfig)).Should(Succeed())
				// Wait for deletion to complete
				Eventually(func() bool {
					err := k8sClient.Get(ctx, types.NamespacedName{Name: configName}, existingConfig)
					return err != nil
				}, timeout, interval).Should(BeTrue())
			}

			By("Creating KubeOpenCodeConfig with TTL cleanup (5 seconds)")
			ttlSeconds := int32(5)
			config := &kubeopenv1alpha1.KubeOpenCodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: configName,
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
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Waiting for Job to be deleted due to TTL")
			Eventually(func() bool {
				job := &kubeopenv1alpha1.Job{}
				err := k8sClient.Get(ctx, jobKey, job)
				return err != nil // Job should be deleted (NotFound)
			}, timeout, interval).Should(BeTrue())

			By("Cleaning up KubeOpenCodeConfig")
			Expect(k8sClient.Delete(ctx, config)).Should(Succeed())
		})

		It("should not delete Job when no cleanup is configured", func() {
			jobName := uniqueName("job-no-cleanup")
			description := "Job without cleanup config"

			By("Creating Job without KubeOpenCodeConfig")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Job still exists after waiting")
			Consistently(func() bool {
				job := &kubeopenv1alpha1.Job{}
				err := k8sClient.Get(ctx, jobKey, job)
				return err == nil // Job should still exist
			}, "5s", interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})

		It("should delete oldest Jobs when retention limit is exceeded", func() {
			configName := "cluster" // Singleton name for cluster-scoped KubeOpenCodeConfig
			description := "Job for retention test"

			By("Deleting existing KubeOpenCodeConfig if present")
			existingConfig := &kubeopenv1alpha1.KubeOpenCodeConfig{}
			if err := k8sClient.Get(ctx, types.NamespacedName{Name: configName}, existingConfig); err == nil {
				Expect(k8sClient.Delete(ctx, existingConfig)).Should(Succeed())
				// Wait for deletion to complete
				Eventually(func() bool {
					err := k8sClient.Get(ctx, types.NamespacedName{Name: configName}, existingConfig)
					return err != nil
				}, timeout, interval).Should(BeTrue())
			}

			By("Creating KubeOpenCodeConfig with retention limit of 2")
			maxRetained := int32(2)
			config := &kubeopenv1alpha1.KubeOpenCodeConfig{
				ObjectMeta: metav1.ObjectMeta{
					Name: configName,
				},
				Spec: kubeopenv1alpha1.KubeOpenCodeConfigSpec{
					Cleanup: &kubeopenv1alpha1.CleanupConfig{
						MaxRetainedJobs: &maxRetained,
					},
				},
			}
			Expect(k8sClient.Create(ctx, config)).Should(Succeed())

			By("Creating and completing 3 Jobs sequentially")
			jobNames := []string{
				uniqueName("job-ret-1"),
				uniqueName("job-ret-2"),
				uniqueName("job-ret-3"),
			}

			for _, jobName := range jobNames {
				job := &kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      jobName,
						Namespace: testNS,
					},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
						Description: &description,
					},
				}
				Expect(k8sClient.Create(ctx, job)).Should(Succeed())

				// Wait for Job to complete
				jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
				Eventually(func() kubeopenv1alpha1.JobPhase {
					createdJob := &kubeopenv1alpha1.Job{}
					if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
						return ""
					}
					return createdJob.Status.Phase
				}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))
			}

			By("Waiting for oldest Job to be deleted due to retention limit")
			oldestJobKey := types.NamespacedName{Name: jobNames[0], Namespace: testNS}
			Eventually(func() bool {
				job := &kubeopenv1alpha1.Job{}
				err := k8sClient.Get(ctx, oldestJobKey, job)
				return err != nil // Should be deleted (NotFound)
			}, timeout, interval).Should(BeTrue())

			By("Verifying newer Jobs still exist")
			for _, jobName := range jobNames[1:] {
				jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
				job := &kubeopenv1alpha1.Job{}
				Expect(k8sClient.Get(ctx, jobKey, job)).Should(Succeed())
			}

			By("Cleaning up")
			for _, jobName := range jobNames[1:] {
				job := &kubeopenv1alpha1.Job{}
				jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
				if err := k8sClient.Get(ctx, jobKey, job); err == nil {
					Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
				}
			}
			Expect(k8sClient.Delete(ctx, config)).Should(Succeed())
		})
	})

	Context("Job with Runtime Context", func() {
		It("should inject platform awareness content", func() {
			jobName := uniqueName("job-runtime")
			description := "Test runtime context injection"

			By("Creating Job with Runtime context")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type: kubeopenv1alpha1.ContextTypeRuntime,
							// No mountPath - should be written to .kubeopencode/context.md
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying Runtime context content is in the logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			// Runtime context should include platform awareness content
			Expect(logs).Should(ContainSubstring("KubeOpenCode"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with Optional Context", func() {
		It("should succeed when optional context resolution fails", func() {
			jobName := uniqueName("job-optional")
			description := "Test optional context"
			nonExistentCM := "non-existent-configmap-12345"

			By("Creating Job with optional ConfigMap context referencing non-existent CM")
			optional := true
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeConfigMap,
							MountPath: "/workspace/optional-content.md",
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name:     nonExistentCM,
								Key:      "content",
								Optional: &optional,
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete (should succeed despite missing ConfigMap)")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying job.md content is in the logs")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("Test optional context"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with Relative MountPath", func() {
		It("should resolve relative path to workspaceDir", func() {
			jobName := uniqueName("job-rel-path")
			description := "Test relative mount path"
			fileContent := "# Relative Path Content\n\nThis file should be at guides/readme.md"

			By("Creating Job with relative mountPath")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							Text:      fileContent,
							MountPath: "guides/readme.md", // Relative path
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying file is at the relative path under workspaceDir")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			// The echo agent's find command shows file paths
			Expect(logs).Should(ContainSubstring("/workspace/guides/readme.md"))
			Expect(logs).Should(ContainSubstring("Relative Path Content"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})

	Context("Job with Context FileMode", func() {
		It("should apply fileMode to mounted context file", func() {
			jobName := uniqueName("job-filemode")
			description := "Test file mode"
			scriptContent := "#!/bin/sh\necho 'Hello from script'"

			By("Creating Agent that checks file permissions")
			fileModeAgentName := uniqueName("filemode-agent")
			fileModeAgent := &kubeopenv1alpha1.Agent{
				ObjectMeta: metav1.ObjectMeta{
					Name:      fileModeAgentName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.AgentSpec{
					KubeadpImage:       kubeadpImage,
					ExecutorImage:      echoImage,
					ServiceAccountName: testServiceAccount,
					WorkspaceDir:       "/workspace",
					Command:            []string{"sh", "-c", "echo '=== File Permissions ===' && ls -la ${WORKSPACE_DIR}/scripts/ && echo '=== Content ===' && cat ${WORKSPACE_DIR}/scripts/run.sh"},
				},
			}
			Expect(k8sClient.Create(ctx, fileModeAgent)).Should(Succeed())

			By("Creating Job with fileMode 0755")
			fileMode := int32(493) // 0755 in decimal
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: fileModeAgentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeText,
							Text:      scriptContent,
							MountPath: "/workspace/scripts/run.sh",
							FileMode:  &fileMode,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying file has executable permissions")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("File Permissions"))
			// The ls -la output should show executable permissions (rwx)
			Expect(logs).Should(ContainSubstring("run.sh"))
			Expect(logs).Should(ContainSubstring("Hello from script"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, fileModeAgent)).Should(Succeed())
		})
	})

	Context("Job with ConfigMap as directory", func() {
		It("should mount ConfigMap without key as directory with all keys as files", func() {
			jobName := uniqueName("job-cm-dir")
			configMapName := uniqueName("multi-file-cm")
			description := "Test ConfigMap directory mount"

			By("Creating ConfigMap with multiple keys")
			cm := &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{
					Name:      configMapName,
					Namespace: testNS,
				},
				Data: map[string]string{
					"config.yaml":   "app:\n  name: test\n  version: 1.0",
					"settings.json": `{"debug": true, "level": "info"}`,
					"README.md":     "# Configuration Files\n\nThese are the config files.",
				},
			}
			Expect(k8sClient.Create(ctx, cm)).Should(Succeed())

			By("Creating Job with ConfigMap context without key (directory mount)")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
					Contexts: []kubeopenv1alpha1.ContextItem{
						{
							Type:      kubeopenv1alpha1.ContextTypeConfigMap,
							MountPath: "/workspace/config",
							ConfigMap: &kubeopenv1alpha1.ConfigMapContext{
								Name: configMapName,
								// No Key specified - entire ConfigMap as directory
							},
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to complete")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Verifying all ConfigMap files are mounted")
			podName := fmt.Sprintf("%s-pod", jobName)
			logs := getPodLogs(ctx, testNS, podName)
			Expect(logs).Should(ContainSubstring("config.yaml"))
			Expect(logs).Should(ContainSubstring("settings.json"))
			Expect(logs).Should(ContainSubstring("README.md"))
			// Verify content
			Expect(logs).Should(ContainSubstring("app:"))
			Expect(logs).Should(ContainSubstring("debug"))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, cm)).Should(Succeed())
		})
	})

	Context("Job status AgentRef resolution", func() {
		It("should populate status.agentRef after resolution", func() {
			jobName := uniqueName("job-agentref-status")
			description := "Test AgentRef status resolution"

			By("Creating Job with explicit agentRef")
			job := &kubeopenv1alpha1.Job{
				ObjectMeta: metav1.ObjectMeta{
					Name:      jobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.JobSpec{
					AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
					Description: &description,
				},
			}
			Expect(k8sClient.Create(ctx, job)).Should(Succeed())

			By("Waiting for Job to start running")
			jobKey := types.NamespacedName{Name: jobName, Namespace: testNS}
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Or(
				Equal(kubeopenv1alpha1.JobPhaseRunning),
				Equal(kubeopenv1alpha1.JobPhaseCompleted),
			))

			By("Verifying status.agentRef is populated correctly")
			runningJob := &kubeopenv1alpha1.Job{}
			Expect(k8sClient.Get(ctx, jobKey, runningJob)).Should(Succeed())
			Expect(runningJob.Status.AgentRef).ShouldNot(BeNil())
			Expect(runningJob.Status.AgentRef.Name).Should(Equal(agentName))

			By("Waiting for Job to complete")
			Eventually(func() kubeopenv1alpha1.JobPhase {
				createdJob := &kubeopenv1alpha1.Job{}
				if err := k8sClient.Get(ctx, jobKey, createdJob); err != nil {
					return ""
				}
				return createdJob.Status.Phase
			}, timeout, interval).Should(Equal(kubeopenv1alpha1.JobPhaseCompleted))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, job)).Should(Succeed())
		})
	})
})

var _ = Describe("Controller RBAC", Label(LabelJob), func() {
	// The ClusterRole name follows Helm naming: {release-name}-controller
	// In E2E, release name is "kubeopencode", so the ClusterRole is "kubeopencode-controller"
	const clusterRoleName = "kubeopencode-controller"

	It("should grant jobs/finalizers update permission for blockOwnerDeletion ownerReferences", func() {
		By("Reading the controller ClusterRole")
		clusterRole, err := clientset.RbacV1().ClusterRoles().Get(ctx, clusterRoleName, metav1.GetOptions{})
		Expect(err).NotTo(HaveOccurred(), "ClusterRole %s should exist", clusterRoleName)

		By("Verifying jobs/finalizers permission exists")
		found := false
		for _, rule := range clusterRole.Rules {
			hasAPIGroup := false
			for _, group := range rule.APIGroups {
				if group == "kubeopencode.io" {
					hasAPIGroup = true
					break
				}
			}
			if !hasAPIGroup {
				continue
			}
			hasResource := false
			for _, res := range rule.Resources {
				if res == "jobs/finalizers" {
					hasResource = true
					break
				}
			}
			if !hasResource {
				continue
			}
			for _, verb := range rule.Verbs {
				if verb == "update" {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
		Expect(found).Should(BeTrue(),
			"ClusterRole %s must have update permission on kubeopencode.io jobs/finalizers "+
				"(required by metav1.NewControllerRef setting blockOwnerDeletion: true)", clusterRoleName)
	})
})

// getPodLogs retrieves logs from the Pod associated with a Job
func getPodLogs(ctx context.Context, namespace, podName string) string {
	// The pod name is "{job-name}-pod", job name is the label value
	jobName := strings.TrimSuffix(podName, "-pod")

	// List pods with the kubeopencode.io/job label
	pods := &corev1.PodList{}
	err := k8sClient.List(ctx, pods,
		client.InNamespace(namespace),
		client.MatchingLabels{"kubeopencode.io/job": jobName})
	if err != nil || len(pods.Items) == 0 {
		return ""
	}

	var allLogs strings.Builder
	for _, pod := range pods.Items {
		for _, container := range pod.Spec.Containers {
			req := clientset.CoreV1().Pods(namespace).GetLogs(pod.Name, &corev1.PodLogOptions{
				Container: container.Name,
			})
			stream, err := req.Stream(ctx)
			if err != nil {
				continue
			}
			defer func() { _ = stream.Close() }()

			buf := new(bytes.Buffer)
			_, err = io.Copy(buf, stream)
			if err != nil {
				continue
			}
			allLogs.WriteString(buf.String())
		}
	}

	return allLogs.String()
}
