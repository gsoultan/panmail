package storage_test

// TestModelMatchesMigrations is the check internal/storage/model promises: the
// migrations are the schema of record, and a model that names a table or a
// column they do not create fails here rather than on the first query in
// production. Each generated package reads its table once, which names every
// column the model declares, on whichever engine the test harness runs.

import (
	"context"
	"testing"

	liteapikey "github.com/gsoultan/panmail/internal/storage/lite/apikey"
	liteemailevent "github.com/gsoultan/panmail/internal/storage/lite/emailevent"
	liteemaileventcounter "github.com/gsoultan/panmail/internal/storage/lite/emaileventcounter"
	liteemaileventtimeseries "github.com/gsoultan/panmail/internal/storage/lite/emaileventtimeseries"
	liteemailmessage "github.com/gsoultan/panmail/internal/storage/lite/emailmessage"
	liteemailprovider "github.com/gsoultan/panmail/internal/storage/lite/emailprovider"
	litefilteredmessage "github.com/gsoultan/panmail/internal/storage/lite/filteredmessage"
	litefilterrule "github.com/gsoultan/panmail/internal/storage/lite/filterrule"
	liteinboundreceipt "github.com/gsoultan/panmail/internal/storage/lite/inboundreceipt"
	liteoutbox "github.com/gsoultan/panmail/internal/storage/lite/outbox"
	litepushdailystat "github.com/gsoultan/panmail/internal/storage/lite/pushdailystat"
	litepushdelivery "github.com/gsoultan/panmail/internal/storage/lite/pushdelivery"
	litepushinvalidtoken "github.com/gsoultan/panmail/internal/storage/lite/pushinvalidtoken"
	litepushmessage "github.com/gsoultan/panmail/internal/storage/lite/pushmessage"
	litepushprovider "github.com/gsoultan/panmail/internal/storage/lite/pushprovider"
	litesendidempotencykey "github.com/gsoultan/panmail/internal/storage/lite/sendidempotencykey"
	litesentcopyjob "github.com/gsoultan/panmail/internal/storage/lite/sentcopyjob"
	litesentcopymailbox "github.com/gsoultan/panmail/internal/storage/lite/sentcopymailbox"
	litesentcopysetting "github.com/gsoultan/panmail/internal/storage/lite/sentcopysetting"
	litesmtpsubmission "github.com/gsoultan/panmail/internal/storage/lite/smtpsubmission"
	litesuppression "github.com/gsoultan/panmail/internal/storage/lite/suppression"
	litesystemsetting "github.com/gsoultan/panmail/internal/storage/lite/systemsetting"
	litetelegrambot "github.com/gsoultan/panmail/internal/storage/lite/telegrambot"
	litetelegramchatmessage "github.com/gsoultan/panmail/internal/storage/lite/telegramchatmessage"
	litetelegramconversation "github.com/gsoultan/panmail/internal/storage/lite/telegramconversation"
	litetelegramdelivery "github.com/gsoultan/panmail/internal/storage/lite/telegramdelivery"
	litetelegrammedia "github.com/gsoultan/panmail/internal/storage/lite/telegrammedia"
	litetelegrammessage "github.com/gsoultan/panmail/internal/storage/lite/telegrammessage"
	litetemplate "github.com/gsoultan/panmail/internal/storage/lite/template"
	litetenant "github.com/gsoultan/panmail/internal/storage/lite/tenant"
	liteuser "github.com/gsoultan/panmail/internal/storage/lite/user"
	liteusertenant "github.com/gsoultan/panmail/internal/storage/lite/usertenant"
	litewebhook "github.com/gsoultan/panmail/internal/storage/lite/webhook"
	litewebhookdelivery "github.com/gsoultan/panmail/internal/storage/lite/webhookdelivery"
	litewhatsappchatmessage "github.com/gsoultan/panmail/internal/storage/lite/whatsappchatmessage"
	litewhatsappconversation "github.com/gsoultan/panmail/internal/storage/lite/whatsappconversation"
	litewhatsappdelivery "github.com/gsoultan/panmail/internal/storage/lite/whatsappdelivery"
	litewhatsappmessage "github.com/gsoultan/panmail/internal/storage/lite/whatsappmessage"
	litewhatsappprovider "github.com/gsoultan/panmail/internal/storage/lite/whatsappprovider"
	litewhatsapptemplate "github.com/gsoultan/panmail/internal/storage/lite/whatsapptemplate"
	pgapikey "github.com/gsoultan/panmail/internal/storage/pg/apikey"
	pgemailevent "github.com/gsoultan/panmail/internal/storage/pg/emailevent"
	pgemaileventcounter "github.com/gsoultan/panmail/internal/storage/pg/emaileventcounter"
	pgemaileventtimeseries "github.com/gsoultan/panmail/internal/storage/pg/emaileventtimeseries"
	pgemailmessage "github.com/gsoultan/panmail/internal/storage/pg/emailmessage"
	pgemailprovider "github.com/gsoultan/panmail/internal/storage/pg/emailprovider"
	pgfilteredmessage "github.com/gsoultan/panmail/internal/storage/pg/filteredmessage"
	pgfilterrule "github.com/gsoultan/panmail/internal/storage/pg/filterrule"
	pginboundreceipt "github.com/gsoultan/panmail/internal/storage/pg/inboundreceipt"
	pgoutbox "github.com/gsoultan/panmail/internal/storage/pg/outbox"
	pgpushdailystat "github.com/gsoultan/panmail/internal/storage/pg/pushdailystat"
	pgpushdelivery "github.com/gsoultan/panmail/internal/storage/pg/pushdelivery"
	pgpushinvalidtoken "github.com/gsoultan/panmail/internal/storage/pg/pushinvalidtoken"
	pgpushmessage "github.com/gsoultan/panmail/internal/storage/pg/pushmessage"
	pgpushprovider "github.com/gsoultan/panmail/internal/storage/pg/pushprovider"
	pgsendidempotencykey "github.com/gsoultan/panmail/internal/storage/pg/sendidempotencykey"
	pgsentcopyjob "github.com/gsoultan/panmail/internal/storage/pg/sentcopyjob"
	pgsentcopymailbox "github.com/gsoultan/panmail/internal/storage/pg/sentcopymailbox"
	pgsentcopysetting "github.com/gsoultan/panmail/internal/storage/pg/sentcopysetting"
	pgsmtpsubmission "github.com/gsoultan/panmail/internal/storage/pg/smtpsubmission"
	pgsuppression "github.com/gsoultan/panmail/internal/storage/pg/suppression"
	pgsystemsetting "github.com/gsoultan/panmail/internal/storage/pg/systemsetting"
	pgtelegrambot "github.com/gsoultan/panmail/internal/storage/pg/telegrambot"
	pgtelegramchatmessage "github.com/gsoultan/panmail/internal/storage/pg/telegramchatmessage"
	pgtelegramconversation "github.com/gsoultan/panmail/internal/storage/pg/telegramconversation"
	pgtelegramdelivery "github.com/gsoultan/panmail/internal/storage/pg/telegramdelivery"
	pgtelegrammedia "github.com/gsoultan/panmail/internal/storage/pg/telegrammedia"
	pgtelegrammessage "github.com/gsoultan/panmail/internal/storage/pg/telegrammessage"
	pgtemplate "github.com/gsoultan/panmail/internal/storage/pg/template"
	pgtenant "github.com/gsoultan/panmail/internal/storage/pg/tenant"
	pguser "github.com/gsoultan/panmail/internal/storage/pg/user"
	pgusertenant "github.com/gsoultan/panmail/internal/storage/pg/usertenant"
	pgwebhook "github.com/gsoultan/panmail/internal/storage/pg/webhook"
	pgwebhookdelivery "github.com/gsoultan/panmail/internal/storage/pg/webhookdelivery"
	pgwhatsappchatmessage "github.com/gsoultan/panmail/internal/storage/pg/whatsappchatmessage"
	pgwhatsappconversation "github.com/gsoultan/panmail/internal/storage/pg/whatsappconversation"
	pgwhatsappdelivery "github.com/gsoultan/panmail/internal/storage/pg/whatsappdelivery"
	pgwhatsappmessage "github.com/gsoultan/panmail/internal/storage/pg/whatsappmessage"
	pgwhatsappprovider "github.com/gsoultan/panmail/internal/storage/pg/whatsappprovider"
	pgwhatsapptemplate "github.com/gsoultan/panmail/internal/storage/pg/whatsapptemplate"

	"github.com/gsoultan/panmail/internal/storetest"
	"github.com/gsoultan/panmail/pkg/db"
	"github.com/gsoultan/storm/v2/runtime"
)

type tableRead struct {
	table string
	read  func(context.Context, runtime.Executor) error
}

func pgReads() []tableRead {
	return []tableRead{
		{pgapikey.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgapikey.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgemailevent.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgemailevent.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgemaileventcounter.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgemaileventcounter.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgemaileventtimeseries.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgemaileventtimeseries.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgemailmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgemailmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgemailprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgemailprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgfilteredmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgfilteredmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgfilterrule.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgfilterrule.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pginboundreceipt.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pginboundreceipt.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgoutbox.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgoutbox.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsendidempotencykey.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsendidempotencykey.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsentcopyjob.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsentcopyjob.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsentcopymailbox.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsentcopymailbox.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsentcopysetting.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsentcopysetting.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsmtpsubmission.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsmtpsubmission.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsuppression.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsuppression.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgsystemsetting.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgsystemsetting.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtemplate.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtemplate.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtenant.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtenant.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pguser.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pguser.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgusertenant.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgusertenant.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwebhook.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwebhook.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwebhookdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwebhookdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgpushprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgpushprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgpushmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgpushmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgpushdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgpushdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgpushinvalidtoken.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgpushinvalidtoken.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgpushdailystat.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgpushdailystat.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsappprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsappprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsapptemplate.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsapptemplate.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsappmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsappmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsappdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsappdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsappconversation.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsappconversation.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgwhatsappchatmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgwhatsappchatmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegrambot.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegrambot.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegrammedia.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegrammedia.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegrammessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegrammessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegramdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegramdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegramconversation.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegramconversation.New().Limit(1).List(ctx, ex)
			return err
		}},
		{pgtelegramchatmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := pgtelegramchatmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
	}
}

func liteReads() []tableRead {
	return []tableRead{
		{liteapikey.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteapikey.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteemailevent.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteemailevent.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteemaileventcounter.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteemaileventcounter.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteemaileventtimeseries.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteemaileventtimeseries.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteemailmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteemailmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteemailprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteemailprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litefilteredmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litefilteredmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litefilterrule.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litefilterrule.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteinboundreceipt.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteinboundreceipt.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteoutbox.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteoutbox.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesendidempotencykey.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesendidempotencykey.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesentcopyjob.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesentcopyjob.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesentcopymailbox.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesentcopymailbox.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesentcopysetting.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesentcopysetting.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesmtpsubmission.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesmtpsubmission.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesuppression.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesuppression.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litesystemsetting.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litesystemsetting.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetemplate.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetemplate.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetenant.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetenant.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteuser.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteuser.New().Limit(1).List(ctx, ex)
			return err
		}},
		{liteusertenant.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := liteusertenant.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewebhook.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewebhook.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewebhookdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewebhookdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litepushprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litepushprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litepushmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litepushmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litepushdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litepushdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litepushinvalidtoken.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litepushinvalidtoken.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litepushdailystat.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litepushdailystat.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsappprovider.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsappprovider.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsapptemplate.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsapptemplate.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsappmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsappmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsappdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsappdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsappconversation.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsappconversation.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litewhatsappchatmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litewhatsappchatmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegrambot.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegrambot.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegrammedia.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegrammedia.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegrammessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegrammessage.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegramdelivery.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegramdelivery.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegramconversation.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegramconversation.New().Limit(1).List(ctx, ex)
			return err
		}},
		{litetelegramchatmessage.Table, func(ctx context.Context, ex runtime.Executor) error {
			_, err := litetelegramchatmessage.New().Limit(1).List(ctx, ex)
			return err
		}},
	}
}

func TestModelMatchesMigrations(t *testing.T) {
	st, err := db.StormOf(storetest.NewConnection(t))
	if err != nil {
		t.Fatal(err)
	}
	reads := pgReads()
	if st.Engine == db.EngineSQLite {
		reads = liteReads()
	}
	for _, r := range reads {
		if err := r.read(t.Context(), st.DB); err != nil {
			t.Errorf("%s: the model does not match the migrated table: %v", r.table, err)
		}
	}
}
