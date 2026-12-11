import type { MessageInitShape } from '@bufbuild/protobuf';
import { pushClient as client } from '../../../services/client';
import type {
  ListPushDeliveriesRequestSchema,
  PushProviderSchema,
  SendPushRequestSchema,
  GetPushReportRequestSchema,
} from '../../../api/panmail/v1/push_pb';

export type ProviderInit = MessageInitShape<typeof PushProviderSchema>;
export type SendInit = MessageInitShape<typeof SendPushRequestSchema>;
export type DeliveriesQuery = MessageInitShape<typeof ListPushDeliveriesRequestSchema>;
export type ReportQuery = MessageInitShape<typeof GetPushReportRequestSchema>;

export const pushService = {
  listProviders: () => client.listPushProviders({}),
  createProvider: (provider: ProviderInit) => client.createPushProvider({ provider }),
  updateProvider: (provider: ProviderInit) => client.updatePushProvider({ provider }),
  deleteProvider: (id: string) => client.deletePushProvider({ id }),
  // A stored provider by id, or a draft not saved yet: FCM validates a
  // message to a test topic, sending nothing.
  verifyProvider: (id: string, provider?: ProviderInit) =>
    client.verifyPushProvider(provider ? { provider } : { id }),
  send: (req: SendInit) => client.sendPush(req),
  validate: (push: SendInit) => client.validatePush({ push }),
  getMessage: (id: string) => client.getPushMessage({ id }),
  listDeliveries: (q: DeliveriesQuery) => client.listPushDeliveries(q),
  getReport: (q: ReportQuery) => client.getPushReport(q),
  listInvalidTokens: (pageSize: number, pageToken?: string) =>
    client.listInvalidPushTokens({ pageSize, pageToken }),
  clearInvalidToken: (tokenHash: string) => client.clearInvalidPushToken({ tokenHash }),
  retry: (deliveryIds: string[]) => client.retryPushDeliveries({ deliveryIds }),
};
