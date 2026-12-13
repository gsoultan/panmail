import type { MessageInitShape } from '@bufbuild/protobuf';
import { whatsappClient as client } from '../../../services/client';
import type {
  CreateWhatsAppTemplateRequestSchema,
  DiscoverWhatsAppNumbersRequestSchema,
  GetWhatsAppReportRequestSchema,
  ListWhatsAppDeliveriesRequestSchema,
  ReplyWhatsAppRequestSchema,
  SendWhatsAppRequestSchema,
  WhatsAppProviderSchema,
} from '../../../api/panmail/v1/whatsapp_pb';

export type ProviderInit = MessageInitShape<typeof WhatsAppProviderSchema>;
export type DiscoverInit = MessageInitShape<typeof DiscoverWhatsAppNumbersRequestSchema>;
export type TemplateInit = MessageInitShape<typeof CreateWhatsAppTemplateRequestSchema>;
export type SendInit = MessageInitShape<typeof SendWhatsAppRequestSchema>;
export type DeliveriesQuery = MessageInitShape<typeof ListWhatsAppDeliveriesRequestSchema>;
export type ReportQuery = MessageInitShape<typeof GetWhatsAppReportRequestSchema>;
export type ReplyInit = MessageInitShape<typeof ReplyWhatsAppRequestSchema>;

export const whatsappService = {
  // The WhatsApp numbers a Qontak or Meta account holds, from stored credentials
  // (providerId) or ones typed into the form and not saved yet.
  discover: (req: DiscoverInit) => client.discoverWhatsAppNumbers(req),
  listProviders: () => client.listWhatsAppProviders({}),
  createProvider: (provider: ProviderInit) => client.createWhatsAppProvider({ provider }),
  updateProvider: (provider: ProviderInit) => client.updateWhatsAppProvider({ provider }),
  deleteProvider: (id: string) => client.deleteWhatsAppProvider({ id }),
  verifyProvider: (id: string) => client.verifyWhatsAppProvider({ id }),
  connectWebhooks: (providerId: string) => client.connectWhatsAppWebhooks({ providerId }),

  listTemplates: (providerId: string) => client.listWhatsAppTemplates({ providerId }),
  syncTemplates: (providerId: string) => client.syncWhatsAppTemplates({ providerId }),
  createTemplate: (req: TemplateInit) => client.createWhatsAppTemplate(req),

  send: (req: SendInit) => client.sendWhatsApp(req),
  getMessage: (id: string) => client.getWhatsAppMessage({ id }),
  listMessages: (providerId: string) => client.listWhatsAppMessages({ providerId, pageSize: 20 }),
  listDeliveries: (q: DeliveriesQuery) => client.listWhatsAppDeliveries(q),
  retry: (ids: string[]) => client.retryWhatsAppDeliveries({ ids }),
  getReport: (q: ReportQuery) => client.getWhatsAppReport(q),

  listConversations: (providerId: string, query: string) =>
    client.listWhatsAppConversations({ providerId, query, pageSize: 50 }),
  listChat: (conversationId: string) => client.listWhatsAppChatMessages({ conversationId, pageSize: 100 }),
  reply: (req: ReplyInit) => client.replyWhatsApp(req),
  // Everything exchanged with one customer number, templates included, through
  // one of your numbers or all of them.
  history: (providerId: string, number: string, query: string) =>
    client.getWhatsAppHistory({ providerId, number, query }),
  search: (providerId: string, query: string) => client.searchWhatsAppMessages({ providerId, query, pageSize: 50 }),
  markRead: (conversationId: string) => client.markWhatsAppConversationRead({ conversationId }),
  // Stores a file on a Qontak provider's storage, which is the only place
  // Qontak sends media from, and returns the URL to send it by.
  uploadMedia: async (providerId: string, file: File) =>
    (await client.uploadWhatsAppMedia({ providerId, fileName: file.name, content: new Uint8Array(await file.arrayBuffer()) })).url,
};
