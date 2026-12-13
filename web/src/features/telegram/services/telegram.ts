import type { MessageInitShape } from '@bufbuild/protobuf';
import { telegramClient as client } from '../../../services/client';
import type {
  GetTelegramReportRequestSchema,
  ListTelegramDeliveriesRequestSchema,
  ReplyTelegramRequestSchema,
  SendTelegramRequestSchema,
  TelegramBotSchema,
} from '../../../api/panmail/v1/telegram_pb';

export type BotInit = MessageInitShape<typeof TelegramBotSchema>;
export type SendInit = MessageInitShape<typeof SendTelegramRequestSchema>;
export type DeliveriesQuery = MessageInitShape<typeof ListTelegramDeliveriesRequestSchema>;
export type ReportQuery = MessageInitShape<typeof GetTelegramReportRequestSchema>;
export type ReplyInit = MessageInitShape<typeof ReplyTelegramRequestSchema>;

export const telegramService = {
  listBots: () => client.listTelegramBots({}),
  createBot: (bot: BotInit) => client.createTelegramBot({ bot }),
  updateBot: (bot: BotInit) => client.updateTelegramBot({ bot }),
  deleteBot: (id: string) => client.deleteTelegramBot({ id }),
  verifyBot: (id: string) => client.verifyTelegramBot({ id }),
  connectWebhook: (botId: string, dropPendingUpdates = false) => client.connectTelegramWebhook({ botId, dropPendingUpdates }),
  disconnectWebhook: (botId: string) => client.disconnectTelegramWebhook({ botId }),
  // Keeps a file for a week for sends and replies of the bot to carry; Telegram
  // gets it with the first message that uses it.
  uploadMedia: async (botId: string, file: File) =>
    (await client.uploadTelegramMedia({
      botId, fileName: file.name, contentType: file.type, content: new Uint8Array(await file.arrayBuffer()),
    })).mediaId,

  send: (req: SendInit) => client.sendTelegram(req),
  getMessage: (id: string) => client.getTelegramMessage({ id }),
  listMessages: (botId: string) => client.listTelegramMessages({ botId, pageSize: 20 }),
  listDeliveries: (q: DeliveriesQuery) => client.listTelegramDeliveries(q),
  retry: (ids: string[]) => client.retryTelegramDeliveries({ ids }),
  getReport: (q: ReportQuery) => client.getTelegramReport(q),

  listConversations: (botId: string, query: string) =>
    client.listTelegramConversations({ botId, query, pageSize: 100 }),
  // A chat's history, newest first; query searches its text.
  listChat: (conversationId: string, query: string) =>
    client.listTelegramChatMessages({ conversationId, query, pageSize: 200 }),
  search: (botId: string, query: string) => client.searchTelegramMessages({ botId, query, pageSize: 50 }),
  reply: (req: ReplyInit) => client.replyTelegram(req),
  markRead: (conversationId: string) => client.markTelegramConversationRead({ conversationId }),
  download: (chatMessageId: string) => client.downloadTelegramFile({ chatMessageId }),
};
