import { Link } from 'react-router';
import { useList, type ModelInfo } from '../api.ts';
import { useI18n } from '../i18n/index.tsx';
import { Badge, Loaded, Page, Table } from '../ui.tsx';

export function ModelsPage() {
  const { t, code, size } = useI18n();
  const models = useList<ModelInfo>('/models');
  return (
    <Page title={t('nav.models')}>
      <p className="quiet-text">{t('models.note')}</p>
      <Loaded query={{ data: models.items, error: models.error }} empty={t('models.empty')}>
        {(list) => (
          <Table label={t('nav.models')} head={[t('models.model'), t('models.can'), t('models.size'), t('models.where')]}>
            {list.map((m) => (
              <tr key={m.name}>
                <td><strong>{m.name}</strong></td>
                <td>{m.capabilities.map((c) => code('capability', c)).join(', ')}</td>
                <td className="num">{m.sizeMb ? size(m.sizeMb) : '–'}</td>
                <td>
                  <ul className="places">
                    {m.places.map((p) => (
                      <li key={p.nodeId + p.provider}>
                        <Link to={`/nodes/${p.nodeId}`}>{p.nodeName}</Link> <span className="hint">{code('provider', p.type)}</span>
                        {p.type === 'mock' && <Badge tone="warning">{t('models.mock')}</Badge>}
                        {p.external && <Badge tone="warning">{t('models.external')}</Badge>}
                        {!p.healthy && <Badge tone="critical">{t('models.broken')}</Badge>}
                      </li>
                    ))}
                  </ul>
                </td>
              </tr>
            ))}
          </Table>
        )}
      </Loaded>
    </Page>
  );
}
