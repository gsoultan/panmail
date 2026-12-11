import { systemClient as client } from './client';
import type { About, UpdateInfo } from '../api/panmail/v1/system_pb';

export const systemService = {
  getAbout: async (): Promise<About | null> => {
    const res = await client.getAbout({});
    return res.about ?? null;
  },

  // Without force the gateway answers from its last periodic check, so opening
  // the page costs nothing against GitHub's rate limit; the button forces one.
  checkForUpdate: async (force = false): Promise<UpdateInfo | null> => {
    const res = await client.checkForUpdate({ force });
    return res.update ?? null;
  },

  applyUpdate: async (version: string): Promise<UpdateInfo | null> => {
    const res = await client.applyUpdate({ version });
    return res.update ?? null;
  },
};
