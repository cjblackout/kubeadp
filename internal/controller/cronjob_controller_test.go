// Copyright Contributors to the KubeOpenCode project

//go:build integration

// See suite_test.go for explanation of the "integration" build tag pattern.

package controller

import (
	"fmt"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	kubeopenv1alpha1 "github.com/kubeopencode/kubeopencode/api/v1alpha1"
)

var _ = Describe("CronJobController", func() {
	const (
		cronJobNamespace = "default"

		// farFutureSchedule is a schedule that won't fire during tests (Jan 1 at midnight)
		farFutureSchedule = "0 0 1 1 *"

		// everyMinuteSchedule fires every minute for time-based tests
		everyMinuteSchedule = "* * * * *"
	)

	// cronJobTimeout is longer than the default timeout because cron scheduling
	// requires waiting for at least one minute boundary.
	cronJobTimeout := 90 * time.Second

	// newCronJob creates a CronJob with the given name, schedule, and options.
	newCronJob := func(name, schedule string) *kubeopenv1alpha1.CronJob {
		description := fmt.Sprintf("Job from CronJob %s", name)
		return &kubeopenv1alpha1.CronJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: cronJobNamespace,
			},
			Spec: kubeopenv1alpha1.CronJobSpec{
				Schedule: schedule,
				JobTemplate: kubeopenv1alpha1.JobTemplateSpec{
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
						Description: &description,
					},
				},
			},
		}
	}

	Context("Basic scheduling", func() {
		It("Should set nextScheduleTime in status", func() {
			cronJobName := fmt.Sprintf("ct-basic-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, farFutureSchedule)

			By("Creating the CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Verifying nextScheduleTime is set")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			Eventually(func() *metav1.Time {
				if err := k8sClient.Get(ctx, lookup, created); err != nil {
					return nil
				}
				return created.Status.NextScheduleTime
			}, timeout, interval).ShouldNot(BeNil())

			By("Verifying nextScheduleTime is in the future")
			Expect(created.Status.NextScheduleTime.Time.After(time.Now())).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("Job creation on schedule", func() {
		It("Should create a child Job with correct labels and ownerReferences", func() {
			cronJobName := fmt.Sprintf("ct-sched-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)

			By("Creating the CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for a child Job to be created")
			jobList := &kubeopenv1alpha1.JobList{}
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying child Job has correct label")
			childJob := jobList.Items[0]
			Expect(childJob.Labels).Should(HaveKeyWithValue(kubeopenv1alpha1.CronJobLabelKey, cronJobName))

			By("Verifying child Job has ownerReference pointing to CronJob")
			Expect(childJob.OwnerReferences).Should(HaveLen(1))
			Expect(childJob.OwnerReferences[0].Kind).Should(Equal("CronJob"))
			Expect(childJob.OwnerReferences[0].Name).Should(Equal(cronJobName))

			By("Verifying CronJob status is updated")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			updatedCronJob := &kubeopenv1alpha1.CronJob{}
			Eventually(func() *metav1.Time {
				if err := k8sClient.Get(ctx, lookup, updatedCronJob); err != nil {
					return nil
				}
				return updatedCronJob.Status.LastScheduleTime
			}, cronJobTimeout, interval).ShouldNot(BeNil())
			Expect(updatedCronJob.Status.TotalExecutions).Should(BeNumerically(">=", int64(1)))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("Suspend", func() {
		It("Should not create Jobs when suspended and should clear nextScheduleTime", func() {
			cronJobName := fmt.Sprintf("ct-suspend-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)
			suspend := true
			cronJob.Spec.Suspend = &suspend

			By("Creating the suspended CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Verifying nextScheduleTime is nil (suspended)")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			// Wait for reconciliation to happen
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, lookup, created); err != nil {
					return false
				}
				// Check that the Ready condition is set with reason Suspended
				for _, c := range created.Status.Conditions {
					if c.Type == "Ready" && c.Reason == "Suspended" {
						return true
					}
				}
				return false
			}, timeout, interval).Should(BeTrue())

			Expect(created.Status.NextScheduleTime).Should(BeNil())

			By("Verifying no child Jobs exist")
			jobList := &kubeopenv1alpha1.JobList{}
			Consistently(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return -1
				}
				return len(jobList.Items)
			}, 3*time.Second, interval).Should(Equal(0))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("MaxRetainedJobs blocking", func() {
		It("Should not create new Jobs when maxRetainedJobs is reached", func() {
			cronJobName := fmt.Sprintf("ct-maxretain-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)
			maxRetained := int32(2)
			cronJob.Spec.MaxRetainedJobs = &maxRetained

			By("Creating the CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Manually creating child Jobs up to the limit")
			for i := 0; i < int(maxRetained); i++ {
				description := fmt.Sprintf("Manual child job %d", i)
				childJob := &kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      fmt.Sprintf("%s-manual-%d", cronJobName, i),
						Namespace: cronJobNamespace,
						Labels: map[string]string{
							kubeopenv1alpha1.CronJobLabelKey: cronJobName,
						},
					},
					Spec: kubeopenv1alpha1.JobSpec{
						AgentRef:    &kubeopenv1alpha1.AgentReference{Name: testAgentName},
						Description: &description,
					},
				}
				Expect(k8sClient.Create(ctx, childJob)).Should(Succeed())
			}

			By("Verifying controller detects maxRetainedJobs is reached")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			updatedCronJob := &kubeopenv1alpha1.CronJob{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, lookup, updatedCronJob); err != nil {
					return false
				}
				for _, c := range updatedCronJob.Status.Conditions {
					if c.Type == "Ready" && c.Reason == "MaxRetainedJobsReached" {
						return true
					}
				}
				return false
			}, cronJobTimeout, interval).Should(BeTrue())

			By("Verifying no additional Jobs beyond the limit are created")
			jobList := &kubeopenv1alpha1.JobList{}
			Consistently(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return -1
				}
				return len(jobList.Items)
			}, 5*time.Second, interval).Should(Equal(int(maxRetained)))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
			for i := 0; i < int(maxRetained); i++ {
				childJob := &kubeopenv1alpha1.Job{
					ObjectMeta: metav1.ObjectMeta{
						Name:      fmt.Sprintf("%s-manual-%d", cronJobName, i),
						Namespace: cronJobNamespace,
					},
				}
				_ = k8sClient.Delete(ctx, childJob)
			}
		})
	})

	Context("ConcurrencyPolicy Forbid", func() {
		It("Should skip creating new Job when an active Job exists", func() {
			cronJobName := fmt.Sprintf("ct-forbid-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)
			cronJob.Spec.ConcurrencyPolicy = kubeopenv1alpha1.ForbidConcurrent

			By("Creating the CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for the first child Job to be created")
			jobList := &kubeopenv1alpha1.JobList{}
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying the first Job is still active (Running or Pending)")
			// In envtest, Jobs stay in Running phase because there's no real Pod
			// to complete the job. This simulates an active Job.
			firstJobCount := len(jobList.Items)

			By("Verifying CronJob status shows ActiveJobExists condition")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			updatedCronJob := &kubeopenv1alpha1.CronJob{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, lookup, updatedCronJob); err != nil {
					return false
				}
				for _, c := range updatedCronJob.Status.Conditions {
					if c.Type == "Ready" && c.Reason == "ActiveJobExists" {
						return true
					}
				}
				return false
			}, cronJobTimeout, interval).Should(BeTrue())

			By("Verifying no additional Jobs are created while first is active")
			Consistently(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return -1
				}
				return len(jobList.Items)
			}, 5*time.Second, interval).Should(Equal(firstJobCount))

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("Trigger annotation", func() {
		It("Should create a Job immediately when trigger annotation is set and remove the annotation", func() {
			cronJobName := fmt.Sprintf("ct-trigger-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, farFutureSchedule)

			By("Creating the CronJob with far future schedule")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for initial reconciliation")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			Eventually(func() *metav1.Time {
				if err := k8sClient.Get(ctx, lookup, created); err != nil {
					return nil
				}
				return created.Status.NextScheduleTime
			}, timeout, interval).ShouldNot(BeNil())

			By("Verifying no Jobs exist yet (far future schedule)")
			jobList := &kubeopenv1alpha1.JobList{}
			Consistently(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return -1
				}
				return len(jobList.Items)
			}, 2*time.Second, interval).Should(Equal(0))

			By("Adding trigger annotation")
			// Re-fetch to get latest version
			Expect(k8sClient.Get(ctx, lookup, created)).Should(Succeed())
			if created.Annotations == nil {
				created.Annotations = make(map[string]string)
			}
			created.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation] = "true"
			Expect(k8sClient.Update(ctx, created)).Should(Succeed())

			By("Verifying a Job is created immediately")
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, timeout, interval).Should(Equal(1))

			By("Verifying the trigger annotation is removed")
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, lookup, created); err != nil {
					return false
				}
				_, exists := created.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation]
				return !exists
			}, timeout, interval).Should(BeTrue())

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, cronJob)).Should(Succeed())
		})
	})

	Context("ConcurrencyPolicy Replace", func() {
		It("Should stop active Jobs when a new scheduled Job is created", func() {
			cronJobName := fmt.Sprintf("ct-replace-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)
			cronJob.Spec.ConcurrencyPolicy = kubeopenv1alpha1.ReplaceConcurrent

			By("Creating the CronJob with everyMinuteSchedule")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for the first child Job to be created via schedule")
			jobList := &kubeopenv1alpha1.JobList{}
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 1))

			firstJobName := jobList.Items[0].Name

			By("Waiting for the second child Job via next schedule (Replace should stop the first)")
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 2))

			By("Verifying the first Job has stop annotation from Replace policy")
			firstJob := &kubeopenv1alpha1.Job{}
			Eventually(func() bool {
				if err := k8sClient.Get(ctx, types.NamespacedName{Name: firstJobName, Namespace: cronJobNamespace}, firstJob); err != nil {
					return false
				}
				return firstJob.Annotations != nil && firstJob.Annotations["kubeopencode.io/stop"] == "true"
			}, cronJobTimeout, interval).Should(BeTrue())

			By("Cleaning up")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			Expect(k8sClient.Get(ctx, lookup, created)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, created)).Should(Succeed())
		})
	})

	Context("ConcurrencyPolicy Allow", func() {
		It("Should allow multiple Jobs to run concurrently", func() {
			cronJobName := fmt.Sprintf("ct-allow-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, everyMinuteSchedule)
			cronJob.Spec.ConcurrencyPolicy = kubeopenv1alpha1.AllowConcurrent

			By("Creating the CronJob with everyMinuteSchedule")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for the first child Job via schedule")
			jobList := &kubeopenv1alpha1.JobList{}
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 1))

			By("Waiting for the second child Job via next schedule (Allow should keep the first running)")
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, cronJobTimeout, interval).Should(BeNumerically(">=", 2))

			By("Verifying no Jobs have stop annotation (Allow policy)")
			for _, job := range jobList.Items {
				Expect(job.Annotations).ShouldNot(HaveKey("kubeopencode.io/stop"))
			}

			By("Cleaning up")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			Expect(k8sClient.Get(ctx, lookup, created)).Should(Succeed())
			Expect(k8sClient.Delete(ctx, created)).Should(Succeed())
		})
	})

	Context("OwnerReference setup", func() {
		It("Should set correct ownerReference on child Jobs", func() {
			cronJobName := fmt.Sprintf("ct-gc-%d", time.Now().UnixNano())
			cronJob := newCronJob(cronJobName, farFutureSchedule)

			By("Creating the CronJob")
			Expect(k8sClient.Create(ctx, cronJob)).Should(Succeed())

			By("Waiting for initial reconciliation")
			lookup := types.NamespacedName{Name: cronJobName, Namespace: cronJobNamespace}
			created := &kubeopenv1alpha1.CronJob{}
			Eventually(func() *metav1.Time {
				if err := k8sClient.Get(ctx, lookup, created); err != nil {
					return nil
				}
				return created.Status.NextScheduleTime
			}, timeout, interval).ShouldNot(BeNil())

			By("Triggering Job creation via annotation")
			Expect(k8sClient.Get(ctx, lookup, created)).Should(Succeed())
			if created.Annotations == nil {
				created.Annotations = make(map[string]string)
			}
			created.Annotations[kubeopenv1alpha1.CronJobTriggerAnnotation] = "true"
			Expect(k8sClient.Update(ctx, created)).Should(Succeed())

			By("Waiting for child Job to be created")
			jobList := &kubeopenv1alpha1.JobList{}
			Eventually(func() int {
				if err := k8sClient.List(ctx, jobList,
					client.InNamespace(cronJobNamespace),
					client.MatchingLabels{kubeopenv1alpha1.CronJobLabelKey: cronJobName},
				); err != nil {
					return 0
				}
				return len(jobList.Items)
			}, timeout, interval).Should(BeNumerically(">=", 1))

			By("Verifying child Job has ownerReference with controller=true")
			childJob := jobList.Items[0]
			Expect(childJob.OwnerReferences).Should(HaveLen(1))
			Expect(childJob.OwnerReferences[0].Kind).Should(Equal("CronJob"))
			Expect(childJob.OwnerReferences[0].Name).Should(Equal(cronJobName))
			Expect(childJob.OwnerReferences[0].Controller).ShouldNot(BeNil())
			Expect(*childJob.OwnerReferences[0].Controller).Should(BeTrue())

			// Note: Actual garbage collection (cascade delete) is tested in E2E tests.
			// envtest does not run the Kubernetes GC controller.

			By("Cleaning up")
			Expect(k8sClient.Delete(ctx, created)).Should(Succeed())
		})
	})
})
