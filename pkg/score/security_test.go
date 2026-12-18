package score

import "testing"

// An unread authorization-outcome counter or queue-age gauge is a
// question for its owner, never a drop candidate: nobody charts a denied
// login or a stuck queue until the day it matters.
func TestSecurityAndQueueAgeNames(t *testing.T) {
	const sec, age = "security signal (authorization outcome)", "queue-age signal"
	for name, want := range map[string]string{
		"apiserver_authorization_decisions_total":        sec,
		"apiserver_authentication_attempts":              sec,
		"authenticated_user_requests":                    sec,
		"shop_login_attempts_total":                      sec,
		"gateway_authz_denied_total":                     sec,
		"http_requests_forbidden_total":                  sec,
		"grafana_api_login_oauth_total":                  sec,
		"vault_token_permission_denied":                  sec,
		"shop_auth_success_total":                        sec,
		"account_lockouts_total":                         sec,
		`{namespace="oauth2-proxy"}`:                     sec,
		"shop_orders_queue_age_seconds":                  age,
		"queue_oldest_message_age_seconds":               age,
		"sqs_approximate_age_of_oldest_message_seconds":  age,
		"pubsub_subscription_oldest_unacked_message_age": age,
		"worker_queued_job_age_seconds":                  age,
		"author_posts_total":                             "", // not a word of the auth family
		"llm_tokens_total":                               "",
		"image_age_seconds":                              "", // an age, but of no queue
		"shop_page_views_total":                          "",
		"shop_login_attempts_created":                    "",             // a client library's creation timestamp
		"shop_auth_failures_total":                       "error signal", // the older rule says it first
		"shop_payment_queue_depth":                       "queue-depth signal",
	} {
		if got := DormantReason(name, -1); got != want {
			t.Errorf("DormantReason(%q) = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"shop_login_attempts_total", "shop_orders_queue_age_seconds"} {
		if c, _ := Classify(Facts{Name: name, Tier: -1}); c != ClassDormant {
			t.Errorf("unread %s: class %s, want dormant", name, c)
		}
		// An alert or a viewed dashboard still decides the class.
		if c, _ := Classify(Facts{Name: name, Tier: -1, Read: true, HardKeep: true}); c != ClassHardKeep {
			t.Errorf("alerted %s: class %s, want hard_keep", name, c)
		}
	}
}
