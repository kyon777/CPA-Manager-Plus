import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react';
import i18n from '@/i18n';
import { useNotificationStore } from '@/stores/useNotificationStore';
import { usePanelFeatureAvailability } from '@/hooks/usePanelFeatureAvailability';
import {
  usageServiceApi,
  type ApiKeyAlias,
  type ApiKeyAliasesResponse,
  type ModelPricesResponse,
  type ModelPriceSyncResponse,
  type UsageExportResponse,
  type UsageImportResponse,
  type UsageImportSession,
} from '@/services/api/usageService';
import { useAuthStore } from '@/stores';
import { clearModelPrices, loadModelPrices, saveModelPrices, type ModelPrice } from '@/utils/usage';
import {
  cancelUsageImportFile,
  uploadUsageImportFile,
  type UsageImportProgress,
} from '@/features/monitoring/services/usageImportSession';

export interface UsagePayload {
  total_requests?: number;
  success_count?: number;
  failure_count?: number;
  total_tokens?: number;
  apis?: Record<string, unknown>;
  [key: string]: unknown;
}

export interface UseUsageDataReturn {
  usage: UsagePayload | null;
  loading: boolean;
  error: string;
  lastRefreshedAt: Date | null;
  modelPrices: Record<string, ModelPrice>;
  priceProposal?: ModelPricesResponse['proposal'];
  priceBookReady?: boolean;
  apiKeyAliases: ApiKeyAlias[];
  usageServiceAvailable: boolean;
  setModelPrices: (prices: Record<string, ModelPrice>) => Promise<void>;
  loadApiKeyAliases: () => Promise<void>;
  syncModelPrices: (
    models?: string[],
    options?: {
      includeRuntimeModels?: boolean;
    }
  ) => Promise<ModelPriceSyncResponse>;
  exportUsage: () => Promise<UsageExportResponse>;
  importUsage: (file: File, options?: UsageImportOptions) => Promise<UsageImportResponse>;
  cancelUsageImport: (sessionId: string, file?: File) => Promise<UsageImportSession | null>;
  loadUsage: () => Promise<void>;
}

export interface UsageImportOptions {
  signal?: AbortSignal;
  sessionId?: string;
  onProgress?: (progress: UsageImportProgress) => void;
}

export interface UseUsageDataOptions {
  loadUsageEvents?: boolean;
  watchPriceProposal?: boolean;
}

export function useUsageData({
  loadUsageEvents = true,
  watchPriceProposal = false,
}: UseUsageDataOptions = {}): UseUsageDataReturn {
  const managementKey = useAuthStore((state) => state.managementKey);
  const apiBase = useAuthStore((state) => state.apiBase);
  const featureAvailability = usePanelFeatureAvailability();
  const [usage, setUsage] = useState<UsagePayload | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [lastRefreshedAt, setLastRefreshedAt] = useState<Date | null>(null);
  const [modelPrices, setModelPricesState] = useState<Record<string, ModelPrice>>({});
  const [priceProposal, setPriceProposal] = useState<ModelPricesResponse['proposal']>();
  const priceRevision = useRef<string | undefined>(undefined);
  const priceRequest = useRef(0);
  const priceMutation = useRef<number | null>(null);
  const [priceBookReady, setPriceBookReady] = useState(false);
  const acceptBook = useCallback((book: ModelPricesResponse) => {
    priceRevision.current = book.revision;
    setModelPricesState(book.prices ?? {});
    setPriceProposal(book.proposal);
  }, []);
  const [apiKeyAliases, setApiKeyAliases] = useState<ApiKeyAlias[]>([]);
  const [usageServiceAvailable, setUsageServiceAvailable] = useState(false);
  const requestIdRef = useRef(0);
  const aliasRequestIdRef = useRef(0);
  const managerServiceAvailable = featureAvailability.managerServiceAvailable;
  const modelPriceServiceBase = featureAvailability.modelPricesAvailable
    ? featureAvailability.managerServiceBase
    : '';
  const localModelPricesAvailable =
    !modelPriceServiceBase &&
    !featureAvailability.checking &&
    featureAvailability.panelHostConfirmed &&
    featureAvailability.panelHostMode === 'external_panel';
  const usageEventsServiceBase = featureAvailability.requestMonitoringAvailable
    ? featureAvailability.managerServiceBase
    : '';

  useLayoutEffect(() => {
    aliasRequestIdRef.current += 1;
    setApiKeyAliases([]);
    return () => { aliasRequestIdRef.current += 1; };
  }, [apiBase, managementKey, modelPriceServiceBase]);

  useLayoutEffect(() => {
    priceRevision.current = undefined;
    priceMutation.current = null;
    setPriceBookReady(false);
    setPriceProposal(undefined);
    setModelPricesState({});
    return () => { priceRequest.current += 1; };
  }, [apiBase, managementKey, modelPriceServiceBase]);

  const getModelPricesFromApi = useCallback(async (): Promise<ModelPricesResponse> => {
    if (!modelPriceServiceBase) {
      return { prices: {} };
    }
    return usageServiceApi.getModelPrices(modelPriceServiceBase, managementKey);
  }, [managementKey, modelPriceServiceBase]);

  const getApiKeyAliasesFromApi = useCallback(async (): Promise<ApiKeyAliasesResponse> => {
    if (!modelPriceServiceBase) {
      return { items: [] };
    }
    return usageServiceApi.getApiKeyAliases(modelPriceServiceBase, managementKey);
  }, [managementKey, modelPriceServiceBase]);

  const saveModelPricesToApi = useCallback(
    async (prices: Record<string, ModelPrice>): Promise<ModelPricesResponse> => {
      if (!modelPriceServiceBase) {
        throw new Error('model_price_api_unavailable');
      }
      return priceRevision.current
        ? usageServiceApi.saveModelPrices(modelPriceServiceBase, prices, managementKey, priceRevision.current)
        : usageServiceApi.saveModelPrices(modelPriceServiceBase, prices, managementKey);
    },
    [managementKey, modelPriceServiceBase]
  );

  const syncModelPricesFromApi = useCallback(
    async (
      models?: string[],
      options?: {
        includeRuntimeModels?: boolean;
      }
    ): Promise<ModelPriceSyncResponse> => {
      if (!modelPriceServiceBase) {
        throw new Error('model_price_sync_requires_usage_service');
      }
      return usageServiceApi.syncModelPrices(
        modelPriceServiceBase,
        managementKey,
        models,
        options
      );
    },
    [managementKey, modelPriceServiceBase]
  );

  const exportUsageFromApi = useCallback(async (): Promise<UsageExportResponse> => {
    if (!usageEventsServiceBase) {
      throw new Error('usage_import_export_requires_usage_service');
    }
    return usageServiceApi.exportUsage(usageEventsServiceBase, managementKey);
  }, [managementKey, usageEventsServiceBase]);

  const importUsageToApi = useCallback(
    async (file: File, options?: UsageImportOptions): Promise<UsageImportResponse> => {
      if (!usageEventsServiceBase) {
        throw new Error('usage_import_export_requires_usage_service');
      }
      return uploadUsageImportFile({
        base: usageEventsServiceBase,
        managementKey,
        file,
        sessionId: options?.sessionId,
        signal: options?.signal,
        onProgress: options?.onProgress,
      });
    },
    [managementKey, usageEventsServiceBase]
  );

  const cancelUsageImportOnApi = useCallback(
    async (sessionId: string, file?: File): Promise<UsageImportSession | null> => {
      if (!usageEventsServiceBase) {
        throw new Error('usage_import_export_requires_usage_service');
      }
      return cancelUsageImportFile({
        base: usageEventsServiceBase,
        managementKey,
        sessionId,
        file,
      });
    },
    [managementKey, usageEventsServiceBase]
  );

  const loadModelPricesFromStorage = useCallback(async () => {
    const request = ++priceRequest.current;
    const fallbackPrices = loadModelPrices();
    try {
      const response = await getModelPricesFromApi();
      if (priceRequest.current !== request) return;
      priceRevision.current = response.revision;
      if (response.proposal || Object.keys(response.prices ?? {}).length > 0) {
        acceptBook(response);
        setPriceBookReady(true);
        clearModelPrices();
        return;
      }
      if (Object.keys(fallbackPrices).length > 0) {
        const migrated = await saveModelPricesToApi(fallbackPrices);
        if (priceRequest.current !== request) return;
        acceptBook({ ...migrated, prices: migrated.prices ?? fallbackPrices });
        setPriceBookReady(true);
        clearModelPrices();
        return;
      }
      acceptBook(response);
      setPriceBookReady(true);
    } catch {
      if (priceRequest.current !== request) return;
      if (!modelPriceServiceBase) {
        setModelPricesState(fallbackPrices);
      } else if (watchPriceProposal) {
        useNotificationStore.getState().showNotification(i18n.t('notification.refresh_failed'), 'error');
      }
    }
  }, [acceptBook, getModelPricesFromApi, modelPriceServiceBase, saveModelPricesToApi, watchPriceProposal]);

  // Only the editor polls, and never while a previous poll is in flight.
  // A delayed response must not overwrite an in-progress mutation or another Manager.
  useEffect(() => {
    if (!watchPriceProposal || !modelPriceServiceBase || priceProposal?.status !== 'pending') return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      if (priceMutation.current !== null) {
        timer = setTimeout(poll, 3000);
        return;
      }
      const request = priceRequest.current;
      try {
        const next = await getModelPricesFromApi();
        if (cancelled) return;
        if (request === priceRequest.current) {
          acceptBook(next);
          if (next.proposal?.status !== 'pending') return;
        }
      } catch {
        // Keep the last saved proposal visible through transient network errors.
      }
      if (!cancelled) timer = setTimeout(poll, 3000);
    };
    timer = setTimeout(poll, 3000);
    return () => {
      cancelled = true;
      clearTimeout(timer);
    };
  }, [acceptBook, getModelPricesFromApi, modelPriceServiceBase, priceProposal?.id, priceProposal?.status, watchPriceProposal]);

  const loadApiKeyAliases = useCallback(async () => {
    const requestId = aliasRequestIdRef.current + 1;
    aliasRequestIdRef.current = requestId;
    try {
      const response = await getApiKeyAliasesFromApi();
      if (aliasRequestIdRef.current !== requestId) return;
      setApiKeyAliases(Array.isArray(response.items) ? response.items : []);
    } catch {
      if (aliasRequestIdRef.current !== requestId) return;
      useNotificationStore.getState().showNotification(i18n.t('notification.refresh_failed'), 'error');
    }
  }, [getApiKeyAliasesFromApi]);

  const loadUsage = useCallback(async () => {
    const requestId = requestIdRef.current + 1;
    requestIdRef.current = requestId;
    if (!loadUsageEvents) {
      setUsageServiceAvailable(false);
      setUsage(null);
      setLastRefreshedAt(null);
      setLoading(false);
      setError('');
      return;
    }

    setLoading(true);
    setError('');

    try {
      if (!usageEventsServiceBase) {
        setUsageServiceAvailable(false);
        setUsage(null);
        setLastRefreshedAt(null);
        return;
      }
      setUsageServiceAvailable(true);
      const payload = await usageServiceApi.getUsage(usageEventsServiceBase, managementKey);
      if (requestIdRef.current !== requestId) return;
      setUsage(payload ?? null);
      setLastRefreshedAt(new Date());
    } catch (err) {
      if (requestIdRef.current !== requestId) return;
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      if (requestIdRef.current === requestId) {
        setLoading(false);
      }
    }
  }, [loadUsageEvents, managementKey, usageEventsServiceBase]);

  useEffect(() => {
    void loadModelPricesFromStorage();
    void loadApiKeyAliases();
    void loadUsage();
  }, [apiBase, loadApiKeyAliases, loadModelPricesFromStorage, loadUsage]);

  const setModelPrices = useCallback(
    async (prices: Record<string, ModelPrice>) => {
      if (localModelPricesAvailable) {
        saveModelPrices(prices);
        setModelPricesState(prices);
        return;
      }

      // A Manager rejection is not a successful browser-only save.
      if (!priceBookReady) throw new Error('model_price_api_unavailable');
      const request = ++priceRequest.current;
      priceMutation.current = request;
      try {
        const response = await saveModelPricesToApi(prices);
        if (priceRequest.current !== request) return;
        acceptBook({ ...response, prices: response.prices ?? prices });
        clearModelPrices();
      } finally {
        if (priceMutation.current === request) priceMutation.current = null;
      }
    },
    [acceptBook, localModelPricesAvailable, priceBookReady, saveModelPricesToApi]
  );

  const syncModelPrices = useCallback(
    async (
      models?: string[],
      options?: {
        includeRuntimeModels?: boolean;
      }
    ) => {
      const request = ++priceRequest.current;
      priceMutation.current = request;
      try {
        const response = await syncModelPricesFromApi(models, options);
        if (priceRequest.current !== request) return response;
        acceptBook(response);
        setPriceBookReady(true);
        clearModelPrices();
        return response;
      } finally {
        if (priceMutation.current === request) priceMutation.current = null;
      }
    },
    [acceptBook, syncModelPricesFromApi]
  );

  return {
    usage,
    loading,
    error,
    lastRefreshedAt,
    modelPrices,
    priceProposal,
    priceBookReady: localModelPricesAvailable || priceBookReady,
    apiKeyAliases,
    usageServiceAvailable: managerServiceAvailable || usageServiceAvailable,
    setModelPrices,
    loadApiKeyAliases,
    syncModelPrices,
    exportUsage: exportUsageFromApi,
    importUsage: importUsageToApi,
    cancelUsageImport: cancelUsageImportOnApi,
    loadUsage,
  };
}
