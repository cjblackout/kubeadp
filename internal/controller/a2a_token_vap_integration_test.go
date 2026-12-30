// Copyright Contributors to the kubeadp project

//go:build integration

package controller

import (
	"bytes"
	"os"
	"strings"
	"text/template"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"
)

// renderTokenPolicy renders the policy of the chart itself, so the test follows
// every change of the template.
func renderTokenPolicy() []string {
	raw, err := os.ReadFile("../../charts/kubeadp/templates/server/a2a-token-vap.yaml")
	Expect(err).NotTo(HaveOccurred())
	names := map[string]string{
		"kubeadp.namespace":                     "default",
		"kubeadp.fullname":                      "vap",
		"kubeadp.server.serviceAccountName":     "vap-server",
		"kubeadp.controller.serviceAccountName": "vap-controller",
		"kubeadp.labels":                        "test: vap",
	}
	tpl, err := template.New("policy").Funcs(template.FuncMap{
		"include": func(name string, _ any) string { return names[name] },
		"nindent": func(n int, s string) string { return "\n" + strings.Repeat(" ", n) + s },
		"quote":   func(s string) string { return `"` + s + `"` },
	}).Parse(string(raw))
	Expect(err).NotTo(HaveOccurred())
	var out bytes.Buffer
	Expect(tpl.Execute(&out, map[string]any{"Values": map[string]any{
		"server":     map[string]any{"enabled": true},
		"controller": map[string]any{"access": map[string]any{"apiAudiences": []string{}}},
	}})).To(Succeed())
	return strings.Split(out.String(), "\n---\n")
}

var _ = Describe("Admission policy for the TokenRequests of the control plane", func() {
	const (
		controllerUser = "vap-controller"
		serverUser     = "vap-server"
		jobAccount     = "kubeadp-job-vap"
		sessionAccount = "kubeadp-session-vap"
		agentAccount   = "kubeadp-agent-vap"
		otherAccount   = "unrelated-vap"
		mesh           = "kubeadp-mesh"
		server         = "kubeadp-server"
		api            = "https://kubernetes.default.svc"
	)

	It("allows exactly the documented audiences", func() {
		var objects []client.Object
		for _, name := range []string{jobAccount, sessionAccount, agentAccount, otherAccount} {
			objects = append(objects, &corev1.ServiceAccount{ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: "default"}})
		}
		// Both callers may create tokens, so that only the policy can refuse.
		objects = append(objects,
			&rbacv1.ClusterRole{
				ObjectMeta: metav1.ObjectMeta{Name: "vap-token"},
				Rules:      []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"serviceaccounts/token"}, Verbs: []string{"create"}}},
			},
			&rbacv1.ClusterRoleBinding{
				ObjectMeta: metav1.ObjectMeta{Name: "vap-token"},
				RoleRef:    rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "ClusterRole", Name: "vap-token"},
				Subjects: []rbacv1.Subject{
					{Kind: "ServiceAccount", Name: controllerUser, Namespace: "default"},
					{Kind: "ServiceAccount", Name: serverUser, Namespace: "default"},
				},
			})
		documents := renderTokenPolicy()
		Expect(documents).To(HaveLen(2))
		policy, binding := &admissionregistrationv1.ValidatingAdmissionPolicy{}, &admissionregistrationv1.ValidatingAdmissionPolicyBinding{}
		Expect(yaml.UnmarshalStrict([]byte(documents[0]), policy)).To(Succeed())
		Expect(yaml.UnmarshalStrict([]byte(documents[1]), binding)).To(Succeed())
		objects = append(objects, policy, binding)
		for _, obj := range objects {
			Expect(k8sClient.Create(ctx, obj)).To(Succeed())
			DeferCleanup(func() { Expect(client.IgnoreNotFound(k8sClient.Delete(ctx, obj))).To(Succeed()) })
		}

		request := func(user, account string, seconds int64, audiences ...string) error {
			c := rest.CopyConfig(cfg)
			c.Impersonate = rest.ImpersonationConfig{UserName: "system:serviceaccount:default:" + user}
			clientset, err := kubernetes.NewForConfig(c)
			Expect(err).NotTo(HaveOccurred())
			_, err = clientset.CoreV1().ServiceAccounts("default").CreateToken(ctx, account, &authv1.TokenRequest{
				Spec: authv1.TokenRequestSpec{Audiences: audiences, ExpirationSeconds: &seconds},
			}, metav1.CreateOptions{})
			return err
		}
		refused := MatchError(ContainSubstring("ValidatingAdmissionPolicy"))

		By("waiting until the policy and the role are in force")
		Eventually(func() error { return request(controllerUser, otherAccount, 3600, mesh) }, "60s", "250ms").Should(refused)
		Eventually(func() error { return request(serverUser, jobAccount, 3600, mesh) }, "60s", "250ms").Should(Succeed())

		for _, tc := range []struct {
			user, account string
			seconds       int64
			audiences     []string
			allowed       bool
		}{
			{controllerUser, jobAccount, 3600, []string{server}, true},
			{controllerUser, sessionAccount, 3600, []string{server}, true},
			{controllerUser, jobAccount, 3600, []string{api}, true},
			{controllerUser, agentAccount, 3600, []string{mesh}, true},
			{controllerUser, agentAccount, 3600, []string{server}, false},
			{controllerUser, otherAccount, 3600, []string{server}, false},
			{controllerUser, jobAccount, 3600, []string{server, mesh}, false},
			{controllerUser, jobAccount, 3600, []string{server, api}, false},
			{controllerUser, jobAccount, 7200, []string{server}, false},
			{serverUser, jobAccount, 3600, []string{server}, false},
			{serverUser, jobAccount, 3600, []string{api}, false},
		} {
			By(tc.user + " asks for " + tc.account + " " + strings.Join(tc.audiences, ","))
			err := request(tc.user, tc.account, tc.seconds, tc.audiences...)
			if tc.allowed {
				Expect(err).NotTo(HaveOccurred())
			} else {
				Expect(err).To(refused)
			}
		}
	})
})
