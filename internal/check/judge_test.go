package check

import (
	"testing"
	"time"

	"vetlore/internal/proxy"
)

func TestRequestRuleWildcardAndBody(t *testing.T) {
	now := time.Now()
	c := &Check{Rules: []Rule{
		{Name: "any device", Request: &RequestRule{Method: "PUT", Path: "/api/devices/*"}, Count: "==2"},
		{Name: "disabled", Request: &RequestRule{Method: "PUT", Path: "/api/devices/*", Body: `"enabled":false`}, Count: "==1"},
		{Name: "exact id", Request: &RequestRule{Method: "GET", Path: "/api/orders/${orderId}"}, Count: "==1"},
	}}
	reqs := []proxy.Entry{
		{Time: now, Listener: "app", Method: "PUT", Path: "/api/devices/abc", Body: `{"name":"t","enabled":true}`},
		{Time: now, Listener: "app", Method: "PUT", Path: "/api/devices/abc?x=1", Body: `{"name":"t","enabled":false}`},
		{Time: now, Listener: "fwd", Method: "PUT", Path: "/api/devices/abc"},
		{Time: now, Listener: "app", Method: "GET", Path: "/api/orders/7"},
		{Time: now, Listener: "app", Method: "GET", Path: "/api/orders/7/items"},
	}
	res := c.Judge(Observed{Requests: reqs, From: now.Add(-time.Second), To: now.Add(time.Second)}, map[string]string{"orderId": "7"})
	for _, r := range res {
		if !r.Pass {
			t.Errorf("%s: expected %s, actual %d", r.Name, r.Expected, r.Actual)
		}
	}
}

func TestShowsTextWholeWord(t *testing.T) {
	els := []string{"Items 12", "2 left", "Total: 3 items"}
	cases := map[string]bool{"2": true, "12": true, "1": false, "3 items": true, "Items": true, "tems": false}
	for text, want := range cases {
		if got := ShowsText(els, text); got != want {
			t.Errorf("ShowsText(%q) = %v, want %v", text, got, want)
		}
	}
}
