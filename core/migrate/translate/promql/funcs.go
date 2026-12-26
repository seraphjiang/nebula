package promql

// fnSpec: min and max argument counts (max -1 = variadic), experimental flag.
type fnSpec struct {
	min, max int
	exp      bool
}

var funcs = map[string]fnSpec{
	"abs": {1, 1, false}, "absent": {1, 1, false}, "absent_over_time": {1, 1, false}, "ceil": {1, 1, false}, "changes": {1, 1, false},
	"clamp": {3, 3, false}, "clamp_max": {2, 2, false}, "clamp_min": {2, 2, false}, "day_of_month": {0, 1, false}, "day_of_week": {0, 1, false},
	"day_of_year": {0, 1, false}, "days_in_month": {0, 1, false}, "delta": {1, 1, false}, "deriv": {1, 1, false}, "exp": {1, 1, false},
	"floor": {1, 1, false}, "histogram_avg": {1, 1, false}, "histogram_count": {1, 1, false}, "histogram_fraction": {3, 3, false},
	"histogram_quantile": {2, 2, false}, "histogram_stddev": {1, 1, false}, "histogram_stdvar": {1, 1, false}, "histogram_sum": {1, 1, false},
	"hour": {0, 1, false}, "idelta": {1, 1, false}, "increase": {1, 1, false}, "irate": {1, 1, false}, "label_join": {3, -1, false},
	"label_replace": {5, 5, false}, "ln": {1, 1, false}, "log10": {1, 1, false}, "log2": {1, 1, false}, "minute": {0, 1, false},
	"month": {0, 1, false}, "predict_linear": {2, 2, false}, "rate": {1, 1, false}, "resets": {1, 1, false}, "round": {1, 2, false},
	"scalar": {1, 1, false}, "sgn": {1, 1, false}, "sort": {1, 1, false}, "sort_desc": {1, 1, false}, "sqrt": {1, 1, false}, "time": {0, 0, false},
	"timestamp": {1, 1, false}, "vector": {1, 1, false}, "year": {0, 1, false}, "pi": {0, 0, false}, "deg": {1, 1, false}, "rad": {1, 1, false},
	"sin": {1, 1, false}, "cos": {1, 1, false}, "tan": {1, 1, false}, "asin": {1, 1, false}, "acos": {1, 1, false}, "atan": {1, 1, false},
	"sinh": {1, 1, false}, "cosh": {1, 1, false}, "tanh": {1, 1, false}, "asinh": {1, 1, false}, "acosh": {1, 1, false}, "atanh": {1, 1, false},
	"avg_over_time": {1, 1, false}, "min_over_time": {1, 1, false}, "max_over_time": {1, 1, false}, "sum_over_time": {1, 1, false},
	"count_over_time": {1, 1, false}, "quantile_over_time": {2, 2, false}, "stddev_over_time": {1, 1, false}, "stdvar_over_time": {1, 1, false},
	"last_over_time": {1, 1, false}, "present_over_time": {1, 1, false}, "holt_winters": {3, 3, false}, "double_exponential_smoothing": {3, 3, false},
	"mad_over_time": {1, 1, true}, "sort_by_label": {2, -1, true}, "sort_by_label_desc": {2, -1, true}, "info": {1, 2, true},
	"ts_of_max_over_time": {1, 1, true}, "ts_of_min_over_time": {1, 1, true}, "ts_of_last_over_time": {1, 1, true},
}

// aggregators: parameterised ones take the parameter as first argument.
var aggs = map[string]struct {
	param bool
	exp   bool
}{
	"sum": {}, "min": {}, "max": {}, "avg": {}, "group": {}, "stddev": {}, "stdvar": {}, "count": {},
	"count_values": {param: true}, "bottomk": {param: true}, "topk": {param: true}, "quantile": {param: true},
	"limitk": {param: true, exp: true}, "limit_ratio": {param: true, exp: true},
}
