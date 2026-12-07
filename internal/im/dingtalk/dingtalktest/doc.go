// Package dingtalktest is a fake DingTalk open platform for tests, on
// httptest: the access token, the Stream gateway's endpoint request and a
// websocket speaking the Stream protocol's frames (bot message callbacks,
// SYSTEM ping and disconnect, the client's acknowledgements), the robot's
// StandardCard send and update, batchSend, the message file download with
// its temporary links, and the old API's media upload. Everything is
// synthetic.
package dingtalktest
