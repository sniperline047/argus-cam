package onvif_test

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"argus/internal/onvif"
)

func fakeCamera(t *testing.T, reply string) *onvif.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/onvif/device_service" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	return onvif.New(host, n, "u", "p")
}

func TestHardwareAddress(t *testing.T) {
	c := fakeCamera(t, `<tds:GetNetworkInterfacesResponse><tds:NetworkInterfaces token="eth0"><tt:Info><tt:Name>eth0</tt:Name><tt:HwAddress>02:00:5E:10:00:03</tt:HwAddress></tt:Info></tds:NetworkInterfaces></tds:GetNetworkInterfacesResponse>`)
	got, err := c.HardwareAddress(context.Background())
	if err != nil || got != "02:00:5e:10:00:03" {
		t.Fatalf("got %q, %v; want 02:00:5e:10:00:03", got, err)
	}

	for name, reply := range map[string]string{
		"missing":    `<tds:GetNetworkInterfacesResponse/>`,
		"unreadable": `<tt:HwAddress>not-an-address</tt:HwAddress>`,
	} {
		if got, err := fakeCamera(t, reply).HardwareAddress(context.Background()); err == nil {
			t.Errorf("%s hardware address: got %q, want an error", name, got)
		}
	}
}

type request struct {
	path, body string
}

func cameraAt(t *testing.T, status int, reply string) (*onvif.Client, *[]request) {
	t.Helper()
	var seen []request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, request{r.URL.Path, string(body)})
		w.WriteHeader(status)
		_, _ = w.Write([]byte(reply))
	}))
	t.Cleanup(srv.Close)
	host, port, err := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := strconv.Atoi(port)
	return onvif.New(host, n, "admin", "secret-word"), &seen
}

func TestCameraErrorsCarryTheCamerasReason(t *testing.T) {
	fault := `<s:Envelope><s:Body><s:Fault><s:Code><s:Value>s:Sender</s:Value></s:Code>` +
		`<s:Reason><s:Text xml:lang="en">Sender not Authorized</s:Text></s:Reason></s:Fault></s:Body></s:Envelope>`
	c, _ := cameraAt(t, http.StatusBadRequest, fault)
	_, err := c.ProfileToken(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 400") || !strings.Contains(err.Error(), "Sender not Authorized") {
		t.Errorf("error = %v, want the status and the camera's reason", err)
	}

	c, _ = cameraAt(t, http.StatusInternalServerError, "")
	_, err = c.HardwareAddress(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") || !strings.Contains(err.Error(), "no reason given") {
		t.Errorf("error = %v, want the status and no reason given", err)
	}
	if strings.Contains(err.Error(), "secret-word") {
		t.Error("the camera password appeared in an error")
	}
}

func TestProfileToken(t *testing.T) {
	c, seen := cameraAt(t, http.StatusOK, `<trt:GetProfilesResponse><trt:Profiles fixed="true" token="Profile_1"><tt:Name>main</tt:Name></trt:Profiles><trt:Profiles token="Profile_2"/></trt:GetProfilesResponse>`)
	got, err := c.ProfileToken(context.Background())
	if err != nil || got != "Profile_1" {
		t.Fatalf("got %q, %v; want the first profile", got, err)
	}
	if (*seen)[0].path != "/onvif/media_service" {
		t.Errorf("profiles were asked at %s", (*seen)[0].path)
	}

	c, _ = cameraAt(t, http.StatusOK, `<trt:GetProfilesResponse/>`)
	if got, err := c.ProfileToken(context.Background()); err == nil {
		t.Errorf("no profile: got %q, want an error", got)
	}
}

func TestMoveAndStopRequests(t *testing.T) {
	c, seen := cameraAt(t, http.StatusOK, `<ok/>`)
	if err := c.Move(context.Background(), `a<b&"c"`, -0.5, 0.25); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(context.Background(), "main"); err != nil {
		t.Fatal(err)
	}
	if len(*seen) != 2 {
		t.Fatalf("camera got %d requests, want 2", len(*seen))
	}
	move, stop := (*seen)[0], (*seen)[1]
	if move.path != "/onvif/ptz_service" || stop.path != "/onvif/ptz_service" {
		t.Errorf("pan and tilt went to %s and %s", move.path, stop.path)
	}
	for _, want := range []string{"<ContinuousMove", `x="-0.50"`, `y="0.25"`, "<ProfileToken>a&lt;b&amp;&#34;c&#34;</ProfileToken>"} {
		if !strings.Contains(move.body, want) {
			t.Errorf("move request is missing %s:\n%s", want, move.body)
		}
	}
	for _, want := range []string{"<Stop", "<ProfileToken>main</ProfileToken>", "<PanTilt>true</PanTilt>"} {
		if !strings.Contains(stop.body, want) {
			t.Errorf("stop request is missing %s:\n%s", want, stop.body)
		}
	}
	for _, r := range *seen {
		if strings.Contains(r.body, "secret-word") {
			t.Error("the camera password was sent in plain text")
		}
		if !strings.Contains(r.body, "<Username>admin</Username>") || !strings.Contains(r.body, "PasswordDigest") {
			t.Error("a request was sent without the signed user name")
		}
	}
}

func TestCameraThatDoesNotAnswer(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	srv.Close()
	n, _ := strconv.Atoi(port)
	if err := onvif.New(host, n, "u", "p").Stop(context.Background(), "main"); err == nil {
		t.Error("a camera that is switched off reported success")
	}
}

func TestARedirectIsNeverFollowed(t *testing.T) {
	var elsewhere int
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { elsewhere++ }))
	t.Cleanup(other.Close)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+"/onvif/device_service", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(srv.Close)
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	n, _ := strconv.Atoi(port)
	if _, err := onvif.New(host, n, "u", "p").HardwareAddress(context.Background()); err == nil {
		t.Error("a redirect was answered as if it were the camera")
	}
	if elsewhere != 0 {
		t.Errorf("the request with the camera login was carried to another address %d times", elsewhere)
	}
}

func TestFaultTextIsQuoted(t *testing.T) {
	c, _ := cameraAt(t, http.StatusBadRequest, "<s:Text>bad\nline</s:Text>")
	_, err := c.ProfileToken(context.Background())
	if err == nil || strings.Contains(err.Error(), "\n") {
		t.Errorf("error %q, want the camera's fault text with its line break escaped", err)
	}
}
