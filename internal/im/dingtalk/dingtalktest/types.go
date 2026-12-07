package dingtalktest

// Request is an API request the server got.
type Request struct {
	Method string
	Path   string
	Token  string // the x-acs-dingtalk-access-token header, or the old API's access_token query
	Body   []byte
}

// Card is a StandardCard send or update as the server got it.
type Card struct {
	BizID          string
	RobotCode      string // sends only
	TemplateID     string // sends only
	Receiver       string // singleChatReceiver, sends only
	CardData       string
	PullStrategy   *bool // sends only
	Body           []byte
	ProcessQueryID string // what the server answered
}

// OTO is a batchSend message.
type OTO struct {
	RobotCode string
	UserIDs   []string
	MsgKey    string
	MsgParam  string
	Body      []byte
	Key       string // the processQueryKey answered
}

// Upload is a media upload.
type Upload struct {
	Type        string // the form field type: image or file
	Name        string // the media part's file name
	ContentType string // the media part's content type
	Data        []byte
	MediaID     string
}

// DownloadRequest is a messageFiles/download request.
type DownloadRequest struct {
	DownloadCode string
	RobotCode    string
}

// Fetch is a GET of a temporary download link.
type Fetch struct {
	Path string
	// Leaked is true when the request carried the access token (header or
	// query) or an Authorization header: the link must be fetched bare.
	Leaked bool
}

// File is what a download code gives.
type File struct {
	Data []byte
	// Status, when not 0 or 200, is answered by the temporary link.
	Status int
}

// Failure is an error answer queued for a path.
type Failure struct {
	Status  int    // HTTP status; 0 is 400
	Code    string // the new API's code, or the old API's errcode as a string
	Message string
	// Hang drops the connection without an answer (a transport error)
	// after the request was handled as success: the platform did the work
	// but the client cannot know.
	Hang bool
}

// Subscription is one entry of the endpoint request's subscriptions.
type Subscription struct {
	Type  string `json:"type"`
	Topic string `json:"topic"`
}
