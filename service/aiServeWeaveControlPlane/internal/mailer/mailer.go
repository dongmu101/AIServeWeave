// Package mailer sends transactional email. Brevo is the only provider; the
// Sender interface exists so the logic layer and its tests do not depend on
// it.
//
// mailer 包发送事务邮件。目前唯一的服务商是 Brevo；Sender 接口的存在是为了让 logic 层及其
// 测试不依赖具体服务商。
package mailer

import "context"

// Message is one email to one recipient. HTML and Text are both sent, so a
// client that refuses HTML still shows the content.
//
// Message 是发给一个收件人的一封邮件。HTML 与 Text 都会发送，不显示 HTML 的客户端也能看到内容。
type Message struct {
	To      string
	Subject string
	HTML    string
	Text    string
	// Tags label the message in the provider's logs and webhooks.
	//
	// Tags 在服务商的日志与 webhook 中标记这封邮件。
	Tags []string
}

// Sender delivers a Message. An error means the provider did not accept it;
// its text never contains the recipient or a credential.
//
// Sender 投递一封 Message。返回错误表示服务商没有接受它；错误文本从不包含收件人或凭据。
type Sender interface {
	Send(ctx context.Context, msg Message) error
}
