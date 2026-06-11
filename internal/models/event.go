package models

type Event struct {
	ID               string              `json:"id"`
	ReceivedAt       string              `json:"receivedAt"`
	Method           string              `json:"method"`
	Scheme           string              `json:"scheme"`
	Host             string              `json:"host"`
	Path             string              `json:"path"`
	RawPath          string              `json:"rawPath"`
	RawQuery         string              `json:"rawQuery"`
	Query            map[string][]string `json:"query"`
	RemoteAddr       string              `json:"remoteAddr"`
	ForwardedFor     []string            `json:"forwardedFor"`
	ForwardedProto   string              `json:"forwardedProto"`
	ForwardedHost    string              `json:"forwardedHost"`
	CFConnectingIP   string              `json:"cfConnectingIp"`
	Country          string              `json:"country"`
	City             string              `json:"city"`
	Region           string              `json:"region"`
	RayID            string              `json:"rayId"`
	UserAgent        string              `json:"userAgent"`
	ContentLength    int64               `json:"contentLength"`
	TransferEncoding []string            `json:"transferEncoding"`
	Headers          map[string][]string `json:"headers"`
	BodyBase64       string              `json:"bodyBase64"`
	BodyPreview      string              `json:"bodyPreview"`
	BodySHA256       string              `json:"bodySha256"`
}
