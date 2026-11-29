// Copyright Contributors to the KubeOpenCode project

package e2e

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

var _ = Describe("CronJob E2E Tests", Label(LabelCronJob), func() {
	var (
		agent     *kubeopenv1alpha1.Agent
		agentName string
	)

	BeforeEach(func() {
		// Create an Agent with echo executor image for CronJob tests
		agentName = uniqueName("ct-echo")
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

	Context("CronJob creation and status", func() {
		It("should create CronJob with nextScheduleTime set", func() {
			cronJobName := uniqueName("ct-create")
			description := "Scheduled test job"

			By("Creating a CronJob with a far-future schedule")
			cronJob := &kubeopenv1alpha1.CronJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cronJobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.CronJobSpec{
					Schedule: "0 0 1 1 *", // Once a year on Jan 1st
					JobTemplate: kubeopenv1alpha1.JobTemplateSpec{
						Spec: kubeopenv1alpha1.JobSpec{
							AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
							Description: &description,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Verifying CronJob has nextScheduleTime set")
			cronJobKey := types.NamespacedName{Name: cronJobName, Namespace: testNS}
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Status.NextScheduleTime != nil
			}, timeout, interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("Manual trigger", func() {
		It("should create a child Job when trigger annotation is added", func() {
			cronJobName := uniqueName("ct-trigger")
			description := "Manually triggered job"

			By("Creating a CronJob with a far-future schedule")
			cronJob := &kubeopenv1alpha1.CronJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cronJobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.CronJobSpec{
					Schedule: "0 0 1 1 *",
					JobTemplate: kubeopenv1alpha1.JobTemplateSpec{
						Spec: kubeopenv1alpha1.JobSpec{
							AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
							Description: &description,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for CronJob to be reconciled")
			cronJobKey := types.NamespacedName{Name: cronJobName, Namespace: testNS}
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Status.NextScheduleTime != nil
			}, timeout, interval).Should(BeTrue())

			By("Adding trigger annotation")
			Eventually(func() error {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return err
				}
				if ct.Annotations == nil {
					ct.Annotations = make(map[string]string)
				}
				ct.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation] = "true"
				return k8sClient.Update(ctx, ct)
			}, timeout, interval).Should(Succeed())

			By("Verifying a child Job is created with cronjob label")
			Eventually(func() int {
				jobs := &kubeopenv1alpha1.JobList{}
				if err := k8sClient.List(ctx, jobs,
					client.InNamespace(testNS),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName}); err != nil {
					return 0
				}
				return len(jobs.Items)
			}, timeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying trigger annotation is removed")
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				_, exists := ct.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation]
				return !exists
			}, timeout, interval).Should(BeTrue())

			By("Verifying totalExecutions is incremented")
			Eventually(func() int64 {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return 0
				}
				return ct.Status.TotalExecutions
			}, timeout, interval).Should(BeNumerically(">=", 1))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("Suspend and resume", func() {
		It("should clear nextScheduleTime when suspended and restore when resumed", func() {
			cronJobName := uniqueName("ct-suspend")
			description := "Suspend test job"

			By("Creating a CronJob")
			cronJob := &kubeopenv1alpha1.CronJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cronJobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.CronJobSpec{
					Schedule: "0 0 1 1 *",
					JobTemplate: kubeopenv1alpha1.JobTemplateSpec{
						Spec: kubeopenv1alpha1.JobSpec{
							AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
							Description: &description,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for nextScheduleTime to be set")
			cronJobKey := types.NamespacedName{Name: cronJobName, Namespace: testNS}
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Status.NextScheduleTime != nil
			}, timeout, interval).Should(BeTrue())

			By("Suspending the CronJob")
			Eventually(func() error {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return err
				}
				suspend := true
				ct.Spec.Suspend = &suspend
				return k8sClient.Update(ctx, ct)
			}, timeout, interval).Should(Succeed())

			By("Verifying nextScheduleTime is cleared when suspended")
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Spec.Suspend != nil && *ct.Spec.Suspend && ct.Status.NextScheduleTime == nil
			}, timeout, interval).Should(BeTrue())

			By("Resuming the CronJob")
			Eventually(func() error {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return err
				}
				suspend := false
				ct.Spec.Suspend = &suspend
				return k8sClient.Update(ctx, ct)
			}, timeout, interval).Should(Succeed())

			By("Verifying nextScheduleTime is restored after resume")
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Status.NextScheduleTime != nil
			}, timeout, interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("OwnerReference cleanup", func() {
		It("should garbage collect child Jobs when CronJob is deleted", func() {
			cronJobName := uniqueName("ct-owner")
			description := "OwnerRef test job"

			By("Creating a CronJob")
			cronJob := &kubeopenv1alpha1.CronJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      cronJobName,
					Namespace: testNS,
				},
				Spec: kubeopenv1alpha1.CronJobSpec{
					Schedule: "0 0 1 1 *",
					JobTemplate: kubeopenv1alpha1.JobTemplateSpec{
						Spec: kubeopenv1alpha1.JobSpec{
							AgentRef:    &kubeopenv1alpha1.AgentReference{Name: agentName},
							Description: &description,
						},
					},
				},
			}
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for CronJob to be reconciled")
			cronJobKey := types.NamespacedName{Name: cronJobName, Namespace: testNS}
			Eventually(func() bool {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return false
				}
				return ct.Status.NextScheduleTime != nil
			}, timeout, interval).Should(BeTrue())

			By("Triggering a child Job")
			Eventually(func() error {
				ct := &kubeopenv1alpha1.CronJob{}
				if err := k8sClient.Get(ctx, cronJobKey, ct); err != nil {
					return err
				}
				if ct.Annotations == nil {
					ct.Annotations = make(map[string]string)
				}
				ct.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation] = "true"
				return k8sClient.Update(ctx, ct)
			}, timeout, interval).Should(Succeed())

			By("Waiting for child Job to be created")
			Eventually(func() int {
				jobs := &kubeopenv1alpha1.JobList{}
				if err := k8sClient.List(ctx, jobs,
					client.InNamespace(testNS),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName}); err != nil {
					return 0
				}
				return len(jobs.Items)
			}, timeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying child Job has ownerReference to CronJob")
			jobs := &kubeopenv1alpha1.JobList{}
			Expect(k8sClient.List(ctx, jobs,
				client.InNamespace(testNS),
				client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName})).Should(Succeed())
			Expect(jobs.Items).ShouldNot(BeEmpty())
			childJob := jobs.Items[0]
			Expect(childJob.OwnerReferences).ShouldNot(BeEmpty())
			foundOwner := false
			for _, ref := range childJob.OwnerReferences {
				if ref.Kind == "CronJob" && ref.Name == cronJobName {
					foundOwner = true
					break
				}
			}
			Expect(foundOwner).Should(BeTrue(), "Child Job should have CronJob as owner")

			By("Deleting the CronJob")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())

			By("Verifying child Jobs are garbage collected")
			Eventually(func() int {
				jobs := &kubeopenv1alpha1.JobList{}
				if err := k8sClient.List(ctx, jobs,
					client.InNamespace(testNS),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName}); err != nil {
					return 0
				}
				return len(jobs.Items)
			}, timeout, interval).Should(Equal(0))
		})
	})
})
