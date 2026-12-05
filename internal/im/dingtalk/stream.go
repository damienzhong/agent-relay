package dingtalk

import (
	"context"
	"fmt"
	"os"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/chatbot"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/client"
	"github.com/open-dingtalk/dingtalk-stream-sdk-go/logger"
)

// Reply sends a text back through the message's session webhook.
type Reply func(ctx context.Context, text string) error

// Handler receives each robot message. It must return quickly.
type Handler func(m Message, reply Reply)

// quietLogger drops SDK logs, which can include raw callback bodies.
type quietLogger struct{}

func (quietLogger) Debugf(string, ...interface{})   {}
func (quietLogger) Infof(string, ...interface{})    {}
func (quietLogger) Warningf(string, ...interface{}) {}
func (quietLogger) Errorf(string, ...interface{})   {}
func (quietLogger) Fatalf(string, ...interface{}) {
	fmt.Fprintln(os.Stderr, "钉钉 SDK 致命错误，退出")
	os.Exit(1)
}

// Start opens the Stream connection. The SDK reconnects on its own.
func Start(ctx context.Context, clientID, clientSecret string, h Handler) (func(), error) {
	logger.SetLogger(quietLogger{})
	cli := client.NewStreamClient(client.WithAppCredential(client.NewAppCredentialConfig(clientID, clientSecret)))
	cli.RegisterChatBotCallbackRouter(func(_ context.Context, d *chatbot.BotCallbackDataModel) ([]byte, error) {
		m := Message{MsgID: d.MsgId, ConversationType: d.ConversationType, ConversationID: d.ConversationId,
			ChatbotCorpID: d.ChatbotCorpId, ChatbotUserID: d.ChatbotUserId, SenderCorpID: d.SenderCorpId,
			SenderStaffID: d.SenderStaffId, SenderID: d.SenderId, Text: d.Text.Content}
		webhook := d.SessionWebhook
		h(m, func(ctx context.Context, text string) error {
			return chatbot.NewChatbotReplier().SimpleReplyMarkdown(ctx, webhook, []byte("AgentRelay"), []byte(text))
		})
		return []byte(""), nil
	})
	if err := cli.Start(ctx); err != nil {
		return nil, fmt.Errorf("钉钉 Stream 连接失败：%w", err)
	}
	return cli.Close, nil
}
