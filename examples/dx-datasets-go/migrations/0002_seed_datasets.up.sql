-- Starter datasets across two organisations so paging, filtering, and
-- cross-organisation isolation work immediately on first boot.
INSERT INTO datasets (
    id, title, description, category, status,
    org_id, org_name, owner_id, created_at
) VALUES
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa1',
        'City Bus Live Ridership 2026',
        'Daily boarding counts across 42 municipal bus corridors.',
        'mobility',
        'published',
        '11111111-1111-4111-8111-111111111111',
        'City Mobility Board',
        '33333333-3333-4333-8333-333333333331',
        now() - interval '3 days'
    ),
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa2',
        'Urban Air Quality Index Stations',
        'Hourly PM2.5 and NO2 readings from 18 city monitoring stations.',
        'environment',
        'published',
        '22222222-2222-4222-8222-222222222222',
        'Clean Air Agency',
        '33333333-3333-4333-8333-333333333332',
        now() - interval '2 days'
    ),
    (
        'aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaa3',
        'Smart Grid Feeder Load (Internal Draft)',
        'Unpublished feeder load telemetry kept visible only to Clean Air Agency.',
        'energy',
        'draft',
        '22222222-2222-4222-8222-222222222222',
        'Clean Air Agency',
        '33333333-3333-4333-8333-333333333332',
        now() - interval '1 day'
    )
ON CONFLICT (id) DO NOTHING;
